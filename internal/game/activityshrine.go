package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 90 (2026-12-11, D142 队列第 3 项): ACTIVITY_TYPE_SHRINE (63), the New
// Year shrine pages 5142 (NewYearShrinePage2024), 5720 (NewYearShrinePage2025)
// and 50298 (WinterFestival2025ShrinePage).
//
// Client (static):
//   - data1 > 0 is the award taken, data2 the wishes made, data3 the start
//     (dayFromStart = DiffDay(data3, now) + 1); both pages need 7 days and 7
//     wishes (NewYearShrinePage.MAX_COUNT 7; the 2025 page's maxDay is its
//     config_id, 7 for 50298) and then send CS_11202 cmd 1;
//     ActivityOperationCommand sets data1 = 1.
//   - a wish is the shipgirls' wish mini game (type 5, Shrine2022View /
//     WinterFestival2025ShrineView): its op 2 (save) done, the view adds 1 to
//     data2 of the running type 63 activity (Shrine2022View.OnSendMiniGameOPDone).
//     So miniGameSpecialOp counts it here.
//
// The award (wiki, item_data_statistics): 7 wishes give the 7-choose-1
// invitation of the year, one: 5142 (2023-12-21, 星海逐光) 60457 年贺状
// (usage 2301-2307), 5720 (2024-12-19, 星光下的余晖) 60519 年贺状(2025)
// (2801-2807), 50298 (2025-12-25, 响彻于天穹之音) 60565 心愿卡(2026)
// (3031-3037); the wiki's 7 choosable ships match each invitation's.

const (
	activityTypeShrine = 63
	shrineDays         = 7
)

// Each year's shipgirl game and reward page have the same activity mark.
// Winter 2026 uses hub 81, wish 68775 and count row 8 (seven wishes).
// The seven announced choices match only invitation 62010, options 3511–3517.
const (
	winterShrine2026 = 51707
	winterCardGame   = 90
	winterWishGame   = 92
)

var shrinePages = map[uint32]struct {
	shipGame uint32
	award    uint32
}{
	5142:             {61, 60457},
	5720:             {70, 60519},
	50298:            {79, 60565},
	winterShrine2026: {winterCardGame, 62010},
}

// shrineAward is the invitation a shrine page gives.
func shrineAward(config activityConfig) (uint32, bool) {
	if config.Type != activityTypeShrine {
		return 0, false
	}
	page, ok := shrinePages[config.ID]
	return page.award, ok
}

// A saved card belongs to one year's page, even when reruns overlap.
func (tx *Tx) shrineWishState(gameID uint32, now time.Time) (*db.CommanderActivity, error) {
	for id, page := range shrinePages {
		if page.shipGame != gameID {
			continue
		}
		config := activitySnapshot().configs[id]
		if config.Type != activityTypeShrine {
			return nil, nil
		}
		running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, id, now)
		if err != nil || !running {
			return nil, err
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		return &state, err
	}
	return nil, nil
}

// Pray_activity_tips1: unused daily cards carry over. The page's sent
// count survives both reconnects and the collection of the invitation.
func (tx *Tx) winterCardsLeft(config miniGameConfig, page *db.CommanderActivity, now time.Time) (uint32, error) {
	if page.Data1 != 0 || page.Data2 >= shrineDays {
		return 0, nil
	}
	start := int64(page.Data3)
	if start == 0 {
		// An undated replay starts when this commander opens the hub.
		hub, err := tx.GetMiniGameHub(tx.ctx, db.GetMiniGameHubParams{CommanderID: tx.commanderID, HubID: config.HubID})
		if err != nil {
			return 0, err
		}
		if hub.OpenedAt <= 0 {
			return 0, nil
		}
		start = hub.OpenedAt
	}
	earned := min(activityDayIndex(time.Unix(start, 0), now), shrineDays)
	if earned <= page.Data2 {
		return 0, nil
	}
	return earned - page.Data2, nil
}

// Older saves may contain the buff ID in place of the one-based choice.
// Translate it for the client and duplicate checks without rewriting the row.
func (config miniGameConfig) winterCardChoice(value uint32) uint32 {
	if value <= shrineDays {
		return value
	}
	return uint32(slices.Index(config.shrineChoices, value) + 1)
}

// Shrine2022View sends the selected buff, the card slot and the choice index.
// A player may fill any visible slot with any choice they have not yet used.
func (tx *Tx) checkWinterCard(config miniGameConfig, args []uint32, left uint32) error {
	if len(args) != 5 || len(config.shrineChoices) != shrineDays {
		return errRefused
	}
	buff, slot, choice := args[2], args[3], args[4]
	if slot == 0 || slot > shrineDays || choice == 0 || choice > shrineDays || buff == 0 || config.shrineChoices[choice-1] != buff {
		return errRefused
	}
	values, err := tx.ListMiniGameValues(tx.ctx, db.ListMiniGameValuesParams{CommanderID: tx.commanderID, GameID: winterCardGame})
	if err != nil {
		return err
	}
	visible := left
	for _, value := range values {
		if value.ListKey != miniGameShrineShipsCards || value.Key == 0 || value.Key > shrineDays {
			continue
		}
		stored := config.winterCardChoice(value.Value)
		if value.Key == slot || stored == choice {
			return errRefused
		}
		if stored != 0 {
			visible++
		}
	}
	if slot > visible {
		return errRefused
	}
	return nil
}

// Only games 90 and 92 use this version of datas. Keep each group's
// grants in issue order: [version, buff, unix second, ...]. The seven
// cards can be replaced between two dorm settlements, so the latest
// grant alone cannot describe all the training ticks.
const (
	winterLedgerVersion = 20261224
	winterLifetime      = 24 * 60 * 60
)

type winterBenefit struct {
	ID       uint32 `json:"id"`
	Kind     string `json:"benefit_type"`
	Effect   string `json:"benefit_effect"`
	Lifetime uint32 `json:"max_time"`
}

var winterBenefits map[uint32]winterBenefit

func (config miniGameConfig) winterChoice(id uint32) bool {
	buff := winterBenefits[id]
	if buff.ID != id || buff.Lifetime != winterLifetime || !slices.Contains(config.shrineChoices, id) {
		return false
	}
	switch config.ID {
	case winterCardGame:
		switch id {
		case 151, 156:
			return buff.Kind == "ship_battle_exp" && buff.Effect == "3"
		case 153, 155:
			return buff.Kind == "dorm_exp" && buff.Effect == "3"
		case 152, 154, 157:
			return buff.Kind == "battle_buff" && buff.Effect == "520"
		}
	case winterWishGame:
		switch id {
		case 143:
			return buff.Kind == "skill_learncost_up" && buff.Effect == "300"
		case 144:
			return buff.Kind == "battle_buff" && buff.Effect == "522"
		case 145:
			return buff.Kind == "intimacy_up_extra" && buff.Effect == "1"
		}
	}
	return false
}

func winterOpen(now time.Time) bool {
	hub, open := openActivity(51706, now)
	page, running := openActivity(winterShrine2026, now)
	return open && running && hub.ConfigID == 81 && page.Type == activityTypeShrine && miniGameHub[81].ActID == hub.ID
}

type winterGrant struct {
	id    uint32
	start int64
}

// Old game 92 mixed offerings and paid wishes. A day rollover overwrote
// count, so only a zero balance can safely start a new ledger. Never
// reconstruct grants from a card's slot or from the total gold spent.
func (config miniGameConfig) winterHistory(data db.CommanderMinigameDatum, sent uint32) ([]winterGrant, bool) {
	if len(data.Datas) == 0 {
		return nil, data.Gold == 0
	}
	if len(data.Datas) < 3 || len(data.Datas)%2 != 1 || data.Datas[0] != winterLedgerVersion {
		return nil, false
	}
	n := len(data.Datas) / 2
	if n > int(min(sent, shrineDays)*config.shrineWishes) || data.Gold != uint32(n)*config.shrineCost {
		return nil, false
	}
	grants := make([]winterGrant, 0, n)
	for i := 1; i < len(data.Datas); i += 2 {
		id, start := data.Datas[i], data.Datas[i+1]
		if !config.winterChoice(id) || start == 0 || start > ^uint32(0)-winterLifetime {
			return nil, false
		}
		if len(grants) > 0 && int64(start) < grants[len(grants)-1].start {
			return nil, false
		}
		if config.ID == winterCardGame && slices.ContainsFunc(grants, func(g winterGrant) bool { return g.id == id }) {
			return nil, false
		}
		grants = append(grants, winterGrant{id, int64(start)})
	}
	return grants, true
}

func winterCardHistory(ctx context.Context, q *db.Queries, commander uint32, now time.Time) ([]winterGrant, error) {
	return winterGameHistory(ctx, q, commander, winterCardGame, now)
}

func winterGameHistory(ctx context.Context, q *db.Queries, commander, gameID uint32, now time.Time) ([]winterGrant, error) {
	if !winterOpen(now) {
		return nil, nil
	}
	row, err := q.GetMiniGameData(ctx, db.GetMiniGameDataParams{CommanderID: commander, GameID: gameID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil || len(row.Datas) == 0 {
		return nil, err
	}
	page, err := activityState(ctx, q, commander, activitySnapshot().configs[winterShrine2026])
	if err != nil {
		return nil, err
	}
	config := miniGames[gameID]
	if gameID == winterWishGame && !config.winterWishConfig() {
		return nil, nil
	}
	grants, _ := config.winterHistory(row, page.Data2)
	return grants, nil
}

// CommonBuff.isActivate includes the last second. A new card supersedes
// the previous one immediately, even when both arrived in the same second.
func activeWinterGrant(grants []winterGrant, now int64) winterGrant {
	for i := len(grants) - 1; i >= 0; i-- {
		g := grants[i]
		if g.start <= now {
			if now <= g.start+winterLifetime {
				return g
			}
			break
		}
	}
	return winterGrant{}
}

// PlayerProxy replaces the entire list on 11015. Use the same snapshot
// for login and both successful transactions. The card comes first.
// Battle effects (including 144 -> 522) are applied by the client.
func winterBuffList(ctx context.Context, q *db.Queries, commander uint32, now time.Time) (*protobuf.SC_11015, error) {
	msg := &protobuf.SC_11015{}
	for _, gameID := range []uint32{winterCardGame, winterWishGame} {
		grants, err := winterGameHistory(ctx, q, commander, gameID, now)
		if err != nil {
			return nil, err
		}
		if g := activeWinterGrant(grants, now.Unix()); g.id != 0 {
			msg.BuffList = append(msg.BuffList, &protobuf.BENEFITBUFF{
				Id: proto.Uint32(g.id), Timestamp: proto.Uint32(uint32(g.start + winterLifetime)),
			})
		}
	}
	return msg, nil
}

// Count completed, fed ticks in each half-open interval. No iteration
// over elapsed days, no retroactive bonus for food that ran out.
func winterDormTicks(grants []winterGrant, loaded, period, fed int64) int64 {
	var ticks int64
	for i, g := range grants {
		if winterBenefits[g.id].Kind != "dorm_exp" {
			continue
		}
		last := g.start + winterLifetime
		if i+1 < len(grants) {
			last = min(last, grants[i+1].start-1)
		}
		before := max(g.start-1-loaded, 0) / period
		through := min((last-loaded)/period, fed)
		ticks += max(through-before, 0)
	}
	return ticks
}

func (config miniGameConfig) winterWishConfig() bool {
	return config.ID == winterWishGame && config.Type == miniGameTypeShrine && config.HubID == 81 &&
		config.shrineCost == 5 && config.shrineWishes == 2 && slices.Equal(config.shrineChoices, []uint32{143, 144, 145})
}

func (tx *Tx) winterHarvestBalance(config miniGameConfig, data db.CommanderMinigameDatum, now time.Time) (*protobuf.MINIGAMEDATA, error) {
	if !config.winterWishConfig() || !winterOpen(now) {
		return nil, errRefused
	}
	page, err := tx.shrineWishState(winterCardGame, now)
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, errRefused
	}
	grants, ok := config.winterHistory(data, page.Data2)
	if !ok {
		return nil, errRefused
	}
	gold, err := tx.SumMiniGameGold(tx.ctx, config.ID)
	if err != nil {
		return nil, err
	}
	if gold < 0 || gold > int64(^uint32(0)) {
		return nil, errRefused
	}
	left := min(page.Data2, shrineDays)*config.shrineWishes - uint32(len(grants))
	return &protobuf.MINIGAMEDATA{Id: proto.Uint32(config.ID), Datas: []uint32{left, uint32(gold)}}, nil
}

// shrineOperation answers CS_11202 of a shrine page.
func (game *Game) shrineOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	drops, err := game.shrineApply(client, config, req, time.Now())
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11203{Result: result(nil), AwardList: drops})
}

// shrineApply is shrineOperation without the reply: cmd 1 takes the award once
// 7 days and 7 wishes are reached.
func (game *Game) shrineApply(client *connection.Client, config activityConfig, req *protobuf.CS_11202, now time.Time) ([]*protobuf.DROPINFO, error) {
	item, ok := shrineAward(config)
	if !ok || req.GetCmd() != 1 {
		return nil, errRefused
	}
	var drops []*protobuf.DROPINFO
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
		if err != nil {
			return err
		}
		days := uint32(shrineDays) // data3 = 0: the client's day count is huge
		if state.Data3 != 0 {
			days = activityDayIndex(time.Unix(int64(state.Data3), 0), now)
		}
		if state.Data1 != 0 || days < shrineDays || state.Data2 < shrineDays {
			return errRefused
		}
		state.Data1 = 1
		drops = configDrops([][]uint32{{dropTypeItem, item, 1}})
		if err := tx.grantDrops(drops); err != nil {
			return err
		}
		return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
	})
	if err != nil {
		return nil, err
	}
	return drops, nil
}
