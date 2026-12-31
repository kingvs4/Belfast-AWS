package game

import (
	"context"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
)

const (
	mapTypeElite = 2 // Map.ELITE, not the event hard maps
	// Daily raids use expedition_daily_template IDs. The reserved zero row
	// dates chapter_progress.today_defeat_count and stores shared Hard wins.
	chapterDayID = 0
	// Repairs can happen before the first win. A separate row keeps the
	// repair date from making yesterday's chapter victories current.
	chapterRepairDayID = 1
)

type chapterDay struct {
	current bool
	elite   uint32
	repairs uint32
}

func readChapterDay(ctx context.Context, q *db.Queries, commanderID uint32, now time.Time) (chapterDay, error) {
	rows, err := q.ListDailyLevelCounts(ctx, commanderID)
	if err != nil {
		return chapterDay{}, err
	}
	var day chapterDay
	midnight := startOfDay(now).Unix()
	for _, row := range rows {
		if row.Period != midnight {
			continue
		}
		switch row.DailyID {
		case chapterDayID:
			day.current, day.elite = true, row.Count
		case chapterRepairDayID:
			day.repairs = row.Count
		}
	}
	return day, nil
}

// ChapterConst.GetRepairParams and ChapterOpRoutine.doRepair. Count and
// pay inside the transaction saving the repaired ship's chapter state.
func (tx *Tx) useChapterRepair(now time.Time) error {
	const free, paid, price = 1, 3, 100
	day, err := readChapterDay(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return err
	}
	if day.repairs >= free+paid {
		return errRefused
	}
	if day.repairs >= free {
		if err := tx.SpendShopResource(ResourceGem, price); err != nil {
			return err
		}
	}
	return tx.SaveDailyLevelCount(tx.ctx, db.SaveDailyLevelCountParams{
		CommanderID: tx.commanderID, DailyID: chapterRepairDayID,
		Period: startOfDay(now).Unix(), Count: day.repairs + 1,
	})
}

func (tx *Tx) checkChapterQuota(template *chapterTemplate, now time.Time) error {
	hard := mapChapters[template.mapID].kind == mapTypeElite
	if !hard && template.dailyLimit == 0 {
		return nil
	}
	day, err := readChapterDay(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return err
	}
	if hard && day.elite >= eliteQuota {
		return errRefused
	}
	if day.current && template.dailyLimit > 0 {
		row, err := chapterProgress(tx.ctx, tx.Queries, tx.commanderID, template.id)
		if err != nil {
			return err
		}
		if row.TodayDefeatCount >= template.dailyLimit {
			return errRefused
		}
	}
	return nil
}

// Reset old or undated counters on the first win, inside the same transaction
// as the progress update. A login before then ignores those counters.
func (tx *Tx) recordChapterDay(session *chapterSession, now time.Time) error {
	day, err := readChapterDay(tx.ctx, tx.Queries, tx.commanderID, now)
	if err != nil {
		return err
	}
	if !day.current {
		rows, err := tx.ListChapterProgress(tx.ctx, tx.commanderID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.TodayDefeatCount == 0 {
				continue
			}
			row.TodayDefeatCount = 0
			if err := tx.SaveChapterProgress(tx.ctx, db.SaveChapterProgressParams(row)); err != nil {
				return err
			}
		}
	}
	// ChapterOpCommand only counts a Hard win on the day it started.
	// Chapter-specific limits follow ChapterLevelData.retreat instead.
	start := int64(session.info.GetStartTime())
	midnight := startOfDay(now).Unix()
	hardWin := mapChapters[session.template.mapID].kind == mapTypeElite && start >= midnight && start <= now.Unix()
	if day.current && !hardWin {
		return nil
	}
	if hardWin && day.elite < eliteQuota {
		day.elite++
	}
	if err := tx.SaveDailyLevelCount(tx.ctx, db.SaveDailyLevelCountParams{
		CommanderID: tx.commanderID, DailyID: chapterDayID, Period: midnight, Count: day.elite,
	}); err != nil {
		return err
	}
	if hardWin {
		// The client infers the start from a due time extended by chapterDueExtra.
		// Refresh the shared quota, without appending the login's SP list again.
		msg, err := dailyRaidState(tx.ctx, tx.Queries, tx.commanderID, now)
		if err != nil {
			return err
		}
		msg.EliteExpeditionCount = proto.Uint32(day.elite)
		tx.push(msg)
	}
	return nil
}
