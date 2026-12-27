package game

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 83 (2026-12-11): ACTIVITY_TYPE_VOTE (19), the popularity election's
// stages (1093-1102, activity_vote 40-49). votes.go only answers the ranking.
//
// Client, static:
//   - the tickets are item 65756 (virtual_type 2, activity_vote.ticket_id_period).
//     drop.lua adds a virtual_type 2 drop to data1 of every vote activity and,
//     when it is the stage's ticket_id_period, to data3 (the tickets earned this
//     stage, VoteExchangeScene shows data3 / ticket_period);
//   - the tickets come from the stage's task_period tasks (90201-90275, type 6,
//     award [8, 65756, 10|20]): ordinary tasks (TaskProxy), shown by
//     VoteExchangeScene and claimed with CS_20005 (TaskProgressUpdateCommand
//     submits the finished ones). The page hides them once data3 reaches
//     ticket_period. task_daily (7201-7210) are the ordinary daily tasks, only
//     counted on the page;
//   - VoteCommand sends CS_11202 cmd 1, arg1 the stage (config_id), arg2 the
//     candidate (ship group / virtual ship id), arg3 the tickets; on result 0
//     the client takes arg3 off data1, adds it to data2 and shows award_list;
//   - VoteAwardWindowPage: the stage's rewards are period_reward's targets
//     (30/50/75/100/150) on data2, shown with period_reward_display.
//
// Inferred (no capture, no wiki rule):
//   - the tickets are kept in the wallet and data1 shows what it holds, so the
//     tickets left at the end of a stage carry over to the next one;
//   - the stages share the same task ids: a task accepted before the running
//     stage started is handed out again (deleted and accepted anew at login);
//   - a task of task_period can't be claimed once data3 reached ticket_period;
//   - period_reward_display is one drop per period_reward target, given in the
//     cmd 1 reply that crosses it (period_reward's drop ids 908150-908154 have
//     no content in the data).
// 补丁 101: the votes cast are stored server-wide (vote_tallies_v1, a
// candidate's votes in a stage) and the ranking is built from them (votes.go,
// liveVoteRanking); a vote is only taken for a candidate of that ranking.

const (
	activityTypeVote      = 19 // ActivityConst.ACTIVITY_TYPE_VOTE
	virtualTypeVoteTicket = 2  // item_virtual_data_statistics virtual_type of the vote tickets

	// 补丁 102: activity_event_pt type 7, the votes cast (1110, the PT page
	// 1092's config_client lists; 20 targets 60-1500)
	ptKindVotes = 7
)

// recordPTVotes adds count votes taken to the data1 of the running type 74
// pages that count the votes cast (补丁 102). ActivityPtData shows data1 as the
// points; with pt 0 PlayerResChangeCommand never adds to it, so the server
// does. Inferred: every stage's votes count, whichever stage they were cast in.
func (tx *Tx) recordPTVotes(count uint32) error {
	var ids []uint32
	for id, config := range activitySnapshot().configs {
		if pt, ok := ptBuffEligible(config); ok && pt.Type == ptKindVotes {
			ids = append(ids, id)
		}
	}
	return tx.addActivityPoints(ids, count)
}

// voteTaskPeriod is a stage's task_period, flattened.
func voteTaskPeriod(stage voteStageConfig) []uint32 {
	var groups [][]uint32
	if json.Unmarshal(stage.TaskPeriod, &groups) == nil {
		var ids []uint32
		for _, group := range groups {
			ids = append(ids, group...)
		}
		return ids
	}
	var flat []uint32
	if json.Unmarshal(stage.TaskPeriod, &flat) == nil {
		return flat
	}
	return nil
}

// voteStageRewards are a stage's period_reward targets and the drop of each.
func voteStageRewards(stage voteStageConfig) ([]uint32, [][]uint32) {
	var reward, drops [][]uint32
	if json.Unmarshal(stage.PeriodReward, &reward) != nil || json.Unmarshal(stage.PeriodRewardDisplay, &drops) != nil {
		return nil, nil
	}
	var targets []uint32
	for _, row := range reward {
		if len(row) > 0 {
			targets = append(targets, row[0])
		}
	}
	return targets, drops
}

// runningVotes are the vote activities running at now.
func runningVotes(now time.Time) []activityConfig {
	var running []activityConfig
	for id, config := range activitySnapshot().configs {
		if config.Type != activityTypeVote {
			continue
		}
		if _, open := openActivity(id, now); open {
			running = append(running, config)
		}
	}
	slices.SortFunc(running, func(a, b activityConfig) int { return cmp.Compare(a.ID, b.ID) })
	return running
}

// addVoteTickets stores vote tickets in the wallet and counts them in the
// running stages that take them (data3).
func (tx *Tx) addVoteTickets(id, count uint32, now time.Time) error {
	if err := tx.AddVirtualItem(id, count); err != nil {
		return err
	}
	for _, config := range runningVotes(now) {
		stage, ok := voteStageConfigs[config.ConfigID]
		if !ok || stage.TicketIDPeriod != id {
			continue
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		state.Data3 += count
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
	}
	return nil
}

// voteTicketsHeld is a vote stage's data1, the tickets in the wallet.
func voteTicketsHeld(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (uint32, bool, error) {
	if config.Type != activityTypeVote {
		return 0, false, nil
	}
	stage, ok := voteStageConfigs[config.ConfigID]
	if !ok || stage.TicketIDPeriod == 0 {
		return 0, false, nil
	}
	held, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: stage.TicketIDPeriod})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, true, nil
	}
	if err != nil {
		return 0, false, err
	}
	return held, true, nil
}

// syncVoteTasks gives the commander the task_period tasks of the running
// stages (the ones open at their level); one accepted before its stage
// started is handed out again.
func syncVoteTasks(ctx context.Context, queries *db.Queries, commanderID uint32, now time.Time) (*protobuf.SC_20003, error) {
	running := runningVotes(now)
	if len(running) == 0 {
		return nil, nil
	}
	commander, err := queries.GetCommander(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	var due []uint32
	for _, config := range running {
		stage, ok := voteStageConfigs[config.ConfigID]
		if !ok {
			continue
		}
		start := uint32(0)
		if !config.Time.Start.IsZero() {
			start = uint32(config.Time.Start.Unix())
		}
		for _, id := range voteTaskPeriod(stage) {
			task, ok := taskConfigs[id]
			if !ok || task.Level > commander.Level || slices.Contains(due, id) {
				continue
			}
			held, err := queries.GetTask(ctx, db.GetTaskParams{CommanderID: commanderID, TaskID: id})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err == nil && held.AcceptTime < start {
				if err := queries.DeleteCommanderTask(ctx, db.DeleteCommanderTaskParams{CommanderID: commanderID, TaskID: id}); err != nil {
					return nil, err
				}
			}
			due = append(due, id)
		}
	}
	return acceptTasks(ctx, queries, commanderID, due, uint32(now.Unix()))
}

// voteTaskListed tells whether a stage's task_period lists task id.
func voteTaskListed(id uint32) bool {
	for _, stage := range voteStageConfigs {
		if slices.Contains(voteTaskPeriod(stage), id) {
			return true
		}
	}
	return false
}

// voteTaskAllowed tells whether a claim of task id may go through: a task no
// stage lists isn't this feature's business (true); otherwise a running stage
// lists it. 补丁 117: a full stage (data3 at ticket_period) no longer refuses
// it (see voteTaskFull): TaskProgressUpdateCommand submits every finished,
// unclaimed task_period task of a vote that isn't over, whatever data3 is,
// and SubmitTaskCommand shows errorTip on a result other than 0 and leaves
// the task unclaimed, so a refusal came back at every task progress update.
func voteTaskAllowed(ctx context.Context, queries *db.Queries, commanderID, id uint32, now time.Time) (bool, error) {
	if !voteTaskListed(id) {
		return true, nil
	}
	for _, config := range runningVotes(now) {
		if stage, ok := voteStageConfigs[config.ConfigID]; ok && slices.Contains(voteTaskPeriod(stage), id) {
			return true, nil
		}
	}
	return false, nil
}

// voteTaskFull tells whether task id is a ticket task every running stage
// listing it is full for (data3 reached ticket_period): its claim goes
// through (result 0, the client drops the task) without the tickets
// (补丁 117). syncVoteTasks hands it out again once the next stage starts.
func voteTaskFull(ctx context.Context, queries *db.Queries, commanderID, id uint32, now time.Time) (bool, error) {
	if !voteTaskListed(id) {
		return false, nil
	}
	full := false
	for _, config := range runningVotes(now) {
		stage, ok := voteStageConfigs[config.ConfigID]
		if !ok || !slices.Contains(voteTaskPeriod(stage), id) {
			continue
		}
		state, err := activityState(ctx, queries, commanderID, config)
		if err != nil {
			return false, err
		}
		if stage.TicketPeriod == 0 || state.Data3 < stage.TicketPeriod {
			return false, nil
		}
		full = true
	}
	return full, nil
}

// withoutVoteTickets is drops without the vote tickets (virtual_type 2).
func withoutVoteTickets(drops []*protobuf.DROPINFO) []*protobuf.DROPINFO {
	kept := drops[:0:0]
	for _, drop := range drops {
		if drop.GetType() == dropTypeVItem && vitemLinks[drop.GetId()].VirtualType == virtualTypeVoteTicket {
			continue
		}
		kept = append(kept, drop)
	}
	return kept
}

// voteOperation answers VoteCommand's CS_11202 cmd 1 on a running stage, see
// above. A refused operation gets result 1.
func (game *Game) voteOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) error {
		stage, ok := voteStageConfigs[config.ConfigID]
		count := req.GetArg3()
		if req.GetCmd() != 1 || !ok || stage.IsInGame != 1 || stage.TicketIDPeriod == 0 ||
			req.GetArg1() != config.ConfigID || count == 0 {
			return errRefused
		}
		// 补丁 101: the candidates of a later stage are the earlier stages'
		// places as the votes stored rank them
		ranking, err := liveVoteRanking(tx.ctx, tx.Queries, stage.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(ranking, func(entry voteRanked) bool { return entry.candidate == req.GetArg2() }) {
			return errRefused
		}
		if err := tx.SpendVirtualCounter(stage.TicketIDPeriod, count); err != nil {
			if errors.Is(err, ErrNotEnough) {
				return errRefused
			}
			return err
		}
		if err := tx.Queries.AddVoteTally(tx.ctx, stage.ID, req.GetArg2(), count); err != nil {
			return err
		}
		if err := tx.recordPTVotes(count); err != nil {
			return err
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		before := state.Data2
		state.Data2 += count
		targets, drops := voteStageRewards(stage)
		var due [][]uint32
		for i, target := range targets {
			if i < len(drops) && before < target && target <= state.Data2 {
				due = append(due, drops[i])
			}
		}
		if len(due) > 0 {
			reply.AwardList = configDrops(due)
			if err := tx.grantDrops(reply.AwardList); err != nil {
				return err
			}
		}
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}
