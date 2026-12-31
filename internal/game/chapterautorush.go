package game

import (
	"cmp"
	"database/sql"
	"errors"
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 92: the boss rush handover (ChapterAutoProxy.TYPE.RUSH): a boss rush
// series with an activity_series_enemy_auto row, once cleared, can be run in
// the background like a campaign stage (BossRushFleetSelectView's handover
// button, StartChapterAutoCommand / EndChapterAutoCommand with type 4). Its
// record is the round's seconds, which the client takes from number[1] of
// the cmd 2 SC_11203 of a won round (BossRushSettlementCommand,
// ChapterAutoProxy:UpdateRecord) and from SC_13001's records at login, both
// through GetFixTime, so it is stored raw like the campaign ones.
//
// Only permit sorties prepay archive tickets. Finished permit sorties
// still give no drops or mission progress pending evidence of the awards.

// ChapterAutoProxy.TYPE.RUSH
const chapterAutoRush = 4

// rushAutoConfig is an activity_series_enemy_auto row, keyed by the
// activity_series_enemy series it hands over.
type rushAutoConfig struct {
	ClassExp       uint32  `json:"base_class_exp"` // proficiency a sortie gives
	ExpBooks       uint32  `json:"drop_expbook"`   // all 0 in the table, not given (待核)
	LinkID         uint32  `json:"link_id"`        // the boss rush activity of the series
	OilLimit       uint32  `json:"oil_limit"`      // oil a permit costs (GetOnceOil)
	TimeRate       float64 `json:"time_rate"`
	TimeCorrection int64   `json:"time_correction"`
}

var rushAutoConfigs map[uint32]rushAutoConfig

// loadRushAutoData loads activity_series_enemy_auto; a region without it
// has no boss rush handover (every start is refused).
func loadRushAutoData() error {
	_, err := gamedata.Feature(gamedata.Load("activity_series_enemy_auto", &rushAutoConfigs))
	return err
}

// rushAutoFixTime is ChapterAutoProxy.GetFixTime for TYPE.RUSH.
func rushAutoFixTime(series, record uint32) uint32 {
	config, ok := rushAutoConfigs[series]
	if !ok {
		return record
	}
	return uint32(max(int64(math.Floor(float64(record)*config.TimeRate))+config.TimeCorrection, 1))
}

// recordRushAuto is the handover record a won round sets when it is claimed:
// the seconds since it was started, kept when it beats the series' record
// (SaveChapterAutoRecord keeps the shorter). It is number of the cmd 2
// reply; nothing for a lost round, an E.X one or a series without a row.
func (tx *Tx) recordRushAuto(run *bossRushRun, now time.Time) ([]uint32, error) {
	if !run.won || run.ex || run.startedAt.IsZero() {
		return nil, nil
	}
	if _, ok := rushAutoConfigs[run.series]; !ok {
		return nil, nil
	}
	seconds := uint32(max(now.Unix()-run.startedAt.Unix(), 1))
	err := tx.SaveChapterAutoRecord(tx.ctx, db.SaveChapterAutoRecordParams{
		CommanderID: tx.commanderID, Type: chapterAutoRush, ChapterID: run.series, Seconds: seconds,
	})
	return []uint32{seconds}, err
}

// rushActivityRunning is commanderActivity's open inside a transaction.
func (tx *Tx) rushActivityRunning(id uint32, now time.Time) (bool, error) {
	if _, open := openActivity(id, now); open {
		return true, nil
	}
	own, err := commanderActivities(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return false, err
	}
	_, running := own[id]
	return running, nil
}

// startRushAuto is CS_13012 type 4: num sorties of series id, the first
// ticket_num on a Handover Permit, checked as a campaign handover is (no
// handover running, a record, the day's time, the permits and their oil)
// and with the series' activity running for the commander.
func (tx *Tx) startRushAuto(req *protobuf.CS_13012, now time.Time) ([]*protobuf.CHAPTER_AUTO_BATTLE, error) {
	id, num, tickets := req.GetId(), req.GetNum(), req.GetTicketNum()
	config, ok := rushAutoConfigs[id]
	if !ok || num == 0 || tickets > num {
		return nil, errRefused
	}
	running, err := tx.ListChapterAutoBattles(tx.ctx, tx.commanderID)
	if err != nil || len(running) > 0 {
		return nil, cmp.Or(err, errRefused)
	}
	open, err := tx.rushActivityRunning(config.LinkID, now)
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, errRefused
	}
	record, err := tx.GetChapterAutoRecord(tx.ctx, db.GetChapterAutoRecordParams{CommanderID: tx.commanderID, Type: chapterAutoRush, ChapterID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errRefused
	}
	if err != nil {
		return nil, err
	}
	seconds := rushAutoFixTime(id, record)
	state, err := chapterAutoState(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return nil, err
	}
	if remaining := chapterAutoRemaining(state); remaining <= 0 || remaining <= int64(seconds)*int64(num-1) {
		return nil, errRefused
	}
	expiries, err := tx.spendChapterTickets(chapterTicketMain, tickets, now)
	if err != nil {
		return nil, err
	}
	price, err := rushTicketCost(config.LinkID, id)
	if err != nil {
		return nil, err
	}
	if err := tx.payRemasterTickets(price, tickets); err != nil {
		return nil, err
	}
	oil := config.OilLimit * tickets
	fromStore := min(state.Oil, oil)
	if err := tx.SpendResource(ResourceOil, oil-fromStore); err != nil {
		return nil, err
	}
	state.Oil -= fromStore
	state.TimeUsed += seconds * num
	if err := saveChapterAutoState(tx.ctx, tx.Queries, state); err != nil {
		return nil, err
	}
	var list []*protobuf.CHAPTER_AUTO_BATTLE
	for i := range num {
		row := db.ChapterAutoBattle{
			CommanderID: tx.commanderID,
			Seq:         i,
			Type:        chapterAutoRush,
			ChapterID:   id,
			FinishAt:    now.Unix() + int64(seconds)*int64(i+1),
			Seconds:     seconds,
		}
		if i < uint32(len(expiries)) {
			row.TicketExpireAt = expiries[i]
			row.RushPaid = price
		}
		if err := tx.AddChapterAutoBattle(tx.ctx, db.AddChapterAutoBattleParams(row)); err != nil {
			return nil, err
		}
		list = append(list, chapterAutoBattle(row))
	}
	return list, nil
}

// endRushAuto is CS_13014 of a boss rush handover: base_class_exp per
// finished sortie; the unfinished ones give back their seconds, their
// permits not expired and those permits' oil, stored for the next handover,
// as endChapterAuto does.
func (tx *Tx) endRushAuto(battles []db.ChapterAutoBattle, now time.Time) (*protobuf.SC_13015, error) {
	state, err := chapterAutoState(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return nil, err
	}
	reply := &protobuf.SC_13015{Result: result(nil), WorldAp: proto.Uint32(0)}
	var classExp, refundSeconds, refundOil, refundTickets uint32
	refunds := map[int64]uint32{}
	var refundOrder []int64
	for _, battle := range battles {
		config := rushAutoConfigs[battle.ChapterID]
		ticket := battle.TicketExpireAt > 0
		if battle.FinishAt > now.Unix() {
			refundSeconds += battle.Seconds
			if ticket {
				// Permit expiry affects only the permit. Pre-upgrade rows paid zero.
				refundTickets += battle.RushPaid
				refundOil += config.OilLimit
				if battle.TicketExpireAt >= now.Unix() {
					if refunds[battle.TicketExpireAt] == 0 {
						refundOrder = append(refundOrder, battle.TicketExpireAt)
					}
					refunds[battle.TicketExpireAt]++
				}
			}
			continue
		}
		classExp += config.ClassExp
	}
	if refundTickets > 0 {
		if err := tx.addRemasterTickets(refundTickets); err != nil {
			return nil, err
		}
	}
	for _, expiry := range refundOrder {
		reply.ChapterAutoTicketList = append(reply.ChapterAutoTicketList, &protobuf.CHAPTER_AUTO_TICKET{
			Type: proto.Uint32(chapterTicketMain), Time: proto.Uint32(uint32(expiry)), Num: proto.Uint32(refunds[expiry]),
		})
		err := tx.AddChapterAutoTickets(tx.ctx, db.AddChapterAutoTicketsParams{
			CommanderID: tx.commanderID, Type: chapterTicketMain, ExpireAt: expiry, Count: refunds[expiry],
		})
		if err != nil {
			return nil, err
		}
	}
	reply.Oil = proto.Uint32(refundOil)
	reply.Seconds = proto.Uint32(refundSeconds)
	reply.ClassExp = proto.Uint32(classExp)
	state.Oil += refundOil
	state.TimeUsed -= min(state.TimeUsed, refundSeconds)
	if err := saveChapterAutoState(tx.ctx, tx.Queries, state); err != nil {
		return nil, err
	}
	if err := tx.DeleteChapterAutoBattles(tx.ctx, tx.commanderID); err != nil {
		return nil, err
	}
	return reply, tx.addFlatClassProficiency(classExp, now)
}
