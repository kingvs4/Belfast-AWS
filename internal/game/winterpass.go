package game

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
	"google.golang.org/protobuf/proto"
)

const taskSubShopSkin = 156 // target_id lists eligible shop goods, not skin IDs.

type winterPassConfig struct {
	cruisePassConfig
	Pt uint32 `json:"pt"`
}

var (
	winterPasses map[uint32]winterPassConfig
	winterAwards map[uint32]cruiseAward
	winterGroups map[uint32]battlepassTaskGroup
)

func loadWinterPassData() error {
	_, err := gamedata.Feature(
		gamedata.Load("black_friday_battlepass_event_pt", &winterPasses),
		gamedata.Load("black_friday_battlepass_event_award", &winterAwards),
		gamedata.Load("black_friday_battlepass_task_group", &winterGroups),
	)
	return err
}

// WinterFestival2025TaskPage inherits PSSHei5TaskPage. Group zero is
// available throughout. Each other group opens on its server calendar day.
func winterPassTaskIDs(config activityConfig, now time.Time) []uint32 {
	if _, ok := winterPasses[config.ID]; !ok || !config.Time.Open(now) {
		return nil
	}
	start := config.Time.Start
	if start.IsZero() && config.ID == 7307 {
		// An "always" override loses the original CN timer.
		start = time.Date(2026, time.December, 10, 0, 0, 0, 0, gamedata.Zone())
	}
	day := int(startOfDay(now).Sub(startOfDay(start))/(24*time.Hour)) + 1
	var ids []uint32
	for _, id := range config.tasks {
		group := winterGroups[id]
		if group.IsOntime == 1 && int(group.GroupMask) > day {
			continue
		}
		for _, chain := range group.TaskGroup {
			ids = append(ids, chain...)
		}
	}
	return knownTasks(ids)
}

// The shared winter PT item still links to 7303 in CN. Only credit the
// submitting pass, never the generic wallet or the world cruise counter.
func (tx *Tx) grantWinterTask(config activityConfig, drops []*protobuf.DROPINFO) error {
	pass, ok := winterPasses[config.ID]
	current, open := openActivity(config.ID, time.Now())
	if !ok || !open || current.Type != activityTypePtHei5 || pass.Pt == 0 ||
		len(drops) != 1 || drops[0].GetType() != dropTypeVItem || drops[0].GetId() != pass.Pt {
		return errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, current)
	if err != nil {
		return err
	}
	count := drops[0].GetNumber()
	if count == 0 || count > math.MaxUint32-state.Data1 {
		return errRefused
	}
	state.Data1 += count
	return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// PSSHei5Mediator sends cmd 1 for all reached levels. Paid ownership is
// read only from saved data2, including when a player returns mid-season.
func (tx *Tx) winterPassAward(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	pass, ok := winterPasses[config.ID]
	current, open := openActivity(config.ID, time.Now())
	if !ok || !open || current.Type != activityTypePtHei5 || req.GetCmd() != 1 {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, current)
	if err != nil {
		return nil, err
	}
	return tx.claimPass(state, pass.cruisePassConfig, state.Data1, 4, 0, winterPassDrop)
}

func winterPassDrop(id uint32) []*protobuf.DROPINFO {
	row := winterAwards[id].Drop
	if len(row) != 3 || row[1] == 0 || row[2] == 0 {
		return nil
	}
	kind, item := row[0], row[1]
	switch kind {
	case dropTypeIconFrame:
		if _, ok := iconFrames[item]; !ok {
			return nil
		}
	case dropTypeCombatUI:
		if combatUIs[item].IsUnlock == 0 {
			return nil
		}
	case dropTypeVItem:
		config, open := openActivity(vitemLinks[item].LinkID, time.Now())
		coupon, ok := skinCouponOf(config)
		if !open || !ok || coupon.ItemID != item {
			return nil
		}
	default:
		// Unknown parts and books resolve to actual inventory items before
		// the claim is recorded. Return those same items to the client.
		drops := resolveContent(nil, kind, item, row[2])
		for _, drop := range drops {
			if !storableDrop(drop.GetType(), drop.GetId()) {
				return nil
			}
		}
		return drops
	}
	return []*protobuf.DROPINFO{dropInfo(kind, item, row[2])}
}

// Count only observed server days. The per-activity date and both task
// counters are committed together, including at an online midnight.
func syncWinterLogin(ctx context.Context, q *db.Queries, commanderID uint32, now time.Time) (*protobuf.SC_20202, error) {
	const passID = 7307
	config, open := openActivity(passID, now)
	if !open || config.Type != activityTypePtHei5 {
		return nil, nil
	}
	day := now.In(gamedata.Zone()).Format("2006-01-02")
	last, err := q.GetNewServerDay(ctx, commanderID, passID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if last.Day >= day {
		return nil, nil
	}
	activity := taskActivity{id: passID}
	for _, id := range winterPassTaskIDs(config, now) {
		if taskConfigs[id].SubType == 106 {
			activity.tasks = append(activity.tasks, activityTask{taskID: id})
		}
	}
	if len(activity.tasks) == 0 {
		return nil, nil
	}
	if err := activityTaskProgress(ctx, q, commanderID, []taskActivity{activity}); err != nil {
		return nil, err
	}
	if err := q.SaveNewServerDay(ctx, commanderID, passID, db.NewServerDay{Day: day, Baseline: "{}"}); err != nil {
		return nil, err
	}
	info := &protobuf.ACT_TASK_LIST{ActId: proto.Uint32(passID)}
	for _, task := range activity.tasks {
		if task.finished || task.progress >= taskConfigs[task.taskID].TargetNum {
			continue
		}
		task.progress++
		if err := q.SetActivityTaskProgress(ctx, db.SetActivityTaskProgressParams{
			CommanderID: commanderID, ActID: passID, TaskID: task.taskID, Progress: task.progress,
		}); err != nil {
			return nil, err
		}
		info.Tasks = append(info.Tasks, &protobuf.ACT_TASK{Id: proto.Uint32(task.taskID), Progress: proto.Uint32(task.progress)})
	}
	if len(info.Tasks) == 0 {
		return nil, nil
	}
	return &protobuf.SC_20202{Info: []*protobuf.ACT_TASK_LIST{info}}, nil
}
