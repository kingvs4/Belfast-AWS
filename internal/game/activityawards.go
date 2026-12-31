package game

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// ActivityConst.ACTIVITY_TYPE_* answered by activityAwardOperation: the level
// award (LevelAwardPage), the stage progress award (StoryAwardPage) and the
// world cruise pass (CrusingActivity, CrusingDisplayActPage2).
const (
	activityTypeLevelAward = 4
	activityTypeStoryAward = 59
)

// cruisePayClaimList is the key-value list (commander_activity_key_values) the
// cruise pass keeps its bonus track claims in: CrusingActivity.data2_list is
// the pt of each bonus level claimed, and commander_activities has no column
// for it. item_key is the pt, value 1 once claimed.
const cruisePayClaimList = 3

// activity_level_award row (LevelAwardPage): front_drops are the level steps,
// each [level, [type, id, count]...].
type levelAwardConfig struct {
	FrontDrops [][]json.RawMessage `json:"front_drops"`
}

// activity_event_chapter_award row (StoryAwardPage): award_display[i] is what
// chapter[i] gives, a list of [type, id, count].
type storyAwardConfig struct {
	Chapter      []uint32     `json:"chapter"`
	AwardDisplay [][][]uint32 `json:"award_display"`
}

// battlepass_event_pt row (CrusingActivity:GetCrusingInfo): target[i] is the
// pt of level i+1, award[i] / award_pay[i] its battlepass_event_award ids on
// the base and the bonus track.
type cruisePassConfig struct {
	Target   []uint32 `json:"target"`
	Award    []uint32 `json:"award"`
	AwardPay []uint32 `json:"award_pay"`
}

type cruiseAward struct {
	Drop []uint32 `json:"drop_client"`
}

var (
	levelAwards  map[uint32]levelAwardConfig
	storyAwards  map[uint32]storyAwardConfig
	cruisePass   map[uint32]cruisePassConfig
	cruiseAwards map[uint32]cruiseAward

	// activityAwardsOn is false in a region whose data lacks the level and
	// stage award tables (only CN's client scripts were there to copy them
	// from): those two types then keep answering result 1, as before.
	activityAwardsOn bool
)

// loadActivityAwardData reads the tables of the level award, stage award and
// world cruise operations. The two award tables are one feature, off when the
// region has neither; the cruise pass tables are read as the back-office does.
func loadActivityAwardData() error {
	on, err := gamedata.Feature(
		gamedata.Load("activity_level_award", &levelAwards),
		gamedata.Load("activity_event_chapter_award", &storyAwards),
	)
	if err != nil {
		return err
	}
	activityAwardsOn = on
	return gamedata.LoadAll(
		loadWinterPassData,
		gamedata.Load("battlepass_event_pt", &cruisePass),
		gamedata.Load("battlepass_event_award", &cruiseAwards),
	)
}

// levelAwardStep is the drops of the step of a level, false when the table
// has no such step.
func (config levelAwardConfig) step(level uint32) ([]*protobuf.DROPINFO, bool) {
	for _, row := range config.FrontDrops {
		if len(row) < 2 {
			continue
		}
		var at uint32
		if json.Unmarshal(row[0], &at) != nil || at != level {
			continue
		}
		var drops [][]uint32
		for _, raw := range row[1:] {
			var drop []uint32
			if json.Unmarshal(raw, &drop) != nil {
				return nil, false
			}
			drops = append(drops, drop)
		}
		return configDrops(drops), true
	}
	return nil, false
}

// activityAwardOperation answers CS_11202 of the level award (type 4), the
// stage award (type 59) and the world cruise (type 54). A refused operation
// gets result 1; the client appends arg1 to data1_list itself once it
// succeeds (updateActivityData), the server stores the same.
//   - level award, cmd 1: arg1 is a step's level, given once the commander
//     reached it (LevelAwardPage shows the button at level >= step).
//   - stage award, cmd 1: arg1 is a chapter of the activity's list, given
//     once its progress is 100 (Chapter:isClear), the award_display of its
//     position.
//   - cruise, cmd 4 (EVENT_GET_AWARD_ALL, what the pass page sends): every
//     level reached whose award wasn't claimed, the bonus track's too when
//     data2 is 1. cmd 2 / 3 (a base / bonus level, arg1 its pt) are what
//     ActivityCrusingOPCommand also sends.
//   - winter pass (type 130), cmd 1: claim all eligible levels.
func (game *Game) activityAwardOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(ctx, client, func(tx *Tx) error {
		var err error
		switch config.Type {
		case activityTypeLevelAward:
			reply.AwardList, err = tx.levelAward(config, req)
		case activityTypeStoryAward:
			reply.AwardList, err = tx.storyAward(config, req)
		case activityTypeCruise:
			reply.AwardList, err = tx.cruiseAward(config, req)
		case activityTypePtHei5:
			reply.AwardList, err = tx.winterPassAward(config, req)
		default:
			err = errRefused
		}
		if err != nil {
			return err
		}
		reply.AwardList, err = tx.grantPackRewards(reply.AwardList)
		return err
	})
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// levelAward claims the step of level arg1.
func (tx *Tx) levelAward(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	table, ok := levelAwards[config.ConfigID]
	if !activityAwardsOn || !ok || req.GetCmd() != 1 {
		return nil, errRefused
	}
	level := req.GetArg1()
	drops, ok := table.step(level)
	if !ok {
		return nil, errRefused
	}
	commander, err := tx.GetCommander(tx.ctx, tx.commanderID)
	if err != nil {
		return nil, err
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	if commander.Level < level || slices.Contains(state.Data1List, level) {
		return nil, errRefused
	}
	state.Data1List = append(state.Data1List, level)
	return drops, tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// storyAward claims the award of chapter arg1.
func (tx *Tx) storyAward(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	table, ok := storyAwards[config.ConfigID]
	if !activityAwardsOn || !ok || req.GetCmd() != 1 {
		return nil, errRefused
	}
	chapter := req.GetArg1()
	at := slices.Index(table.Chapter, chapter)
	if at < 0 || at >= len(table.AwardDisplay) {
		return nil, errRefused
	}
	progress, err := chapterProgress(tx.ctx, tx.Queries, tx.commanderID, chapter)
	if err != nil {
		return nil, err
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	if progress.Progress < 100 || slices.Contains(state.Data1List, chapter) {
		return nil, errRefused
	}
	state.Data1List = append(state.Data1List, chapter)
	return configDrops(table.AwardDisplay[at]), tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// cruiseAwardDrop is the drop of a battlepass_event_award id.
func cruiseAwardDrop(id uint32) []*protobuf.DROPINFO {
	return configDrops([][]uint32{cruiseAwards[id].Drop})
}

// cruiseClaims are the pt of the bonus levels claimed (the key-value list).
func (tx *Tx) cruiseClaims(activityID uint32) (map[uint32]bool, error) {
	lists, err := activityKeyValues(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return nil, err
	}
	claims := map[uint32]bool{}
	for _, entry := range lists[activityID][cruisePayClaimList] {
		claims[entry.GetKey()] = entry.GetValue() > 0
	}
	return claims, nil
}

// cruiseAward claims the cruise pass levels: cmd 4 everything reached, cmd 2
// the base level of pt arg1, cmd 3 its bonus level.
func (tx *Tx) cruiseAward(config activityConfig, req *protobuf.CS_11202) ([]*protobuf.DROPINFO, error) {
	pass, ok := cruisePass[config.ID]
	if !ok {
		return nil, errRefused
	}
	cmd := req.GetCmd()
	if cmd < 2 || cmd > 4 {
		return nil, errRefused
	}
	pt, err := tx.cruisePt()
	if err != nil {
		return nil, err
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	return tx.claimPass(state, pass, pt, cmd, req.GetArg1(), cruiseAwardDrop)
}

// Both pass types persist the thresholds themselves, separately by track.
// A missing drop must not consume a level in a multi-level claim.
func (tx *Tx) claimPass(state db.CommanderActivity, pass cruisePassConfig, pt, cmd, selected uint32, award func(uint32) []*protobuf.DROPINFO) ([]*protobuf.DROPINFO, error) {
	if len(pass.Target) == 0 || len(pass.Award) < len(pass.Target) || len(pass.AwardPay) < len(pass.Target) {
		return nil, errRefused
	}
	paid := state.Data2 == 1
	claims, err := tx.cruiseClaims(state.ActivityID)
	if err != nil {
		return nil, err
	}
	var drops []*protobuf.DROPINFO
	var payClaimed []uint32
	for i, target := range pass.Target {
		if target > pt {
			break
		}
		if cmd != 4 && target != selected {
			continue
		}
		if cmd != 3 && !slices.Contains(state.Data1List, target) {
			state.Data1List = append(state.Data1List, target)
			level := award(pass.Award[i])
			if len(level) == 0 {
				return nil, errRefused
			}
			drops = append(drops, level...)
		}
		if cmd != 2 && paid && !claims[target] {
			payClaimed = append(payClaimed, target)
			level := award(pass.AwardPay[i])
			if len(level) == 0 {
				return nil, errRefused
			}
			drops = append(drops, level...)
		}
	}
	if len(drops) == 0 {
		return nil, errRefused
	}
	for _, target := range payClaimed {
		if err := tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
			CommanderID: tx.commanderID, ActivityID: state.ActivityID, ListKey: cruisePayClaimList, ItemKey: target, Value: 1,
		}); err != nil {
			return nil, err
		}
	}
	slices.Sort(state.Data1List)
	return drops, tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// cruisePayClaims are the claimed bonus levels' pt, ACTIVITYINFO.data2_list.
func cruisePayClaims(lists map[uint32][]*protobuf.KEYVALUE_P11) []uint32 {
	var claims []uint32
	for _, entry := range lists[cruisePayClaimList] {
		if entry.GetValue() > 0 {
			claims = append(claims, entry.GetKey())
		}
	}
	return claims
}
