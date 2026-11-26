package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/ggmolly/belfast/internal/db"
)

// CN SystemGuideMgr records NG007 (90007) when the guide starts, BEFORE
// CS_25002. Tianji's observed first SR tutorial box completes immediately;
// ZHIHUIMIAO3 then promises special guidance and NG008 proceeds to claim it.
// Ordinary first boxes without this guide, other pools and subsequent boxes
// retain their normal training duration.
func firstCatTutorialEligible(ctx context.Context, q *db.Queries, commander uint32, starting bool) (bool, error) {
	done, err := q.HasCatTutorial(ctx, commander)
	if err != nil || done {
		return false, err
	}
	state, err := q.GetMeowfficerState(ctx, commander)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil || state.ReserveTotal != 1 {
		return false, err
	}
	cats, err := q.CountMeowfficers(ctx, commander)
	if err != nil || cats != 0 {
		return false, err
	}
	stories, err := q.ListStories(ctx, commander)
	if err != nil {
		return false, err
	}
	for _, id := range []uint32{30002, 90006, 90007} {
		if !slices.Contains(stories, id) {
			return false, nil
		}
	}
	for _, id := range []uint32{90008, 30004, 90009, 90030} {
		if slices.Contains(stories, id) {
			return false, nil
		}
	}
	return !starting || !slices.Contains(stories, 30003), nil
}

// Recover exactly the already-started first tutorial box at login, atomically
// with the marker. This is not a blanket shortening of every pending box.
func recoverFirstCatTutorial(ctx context.Context, q *db.Queries, commander uint32, now int64) error {
	eligible, err := firstCatTutorialEligible(ctx, q, commander, false)
	if err != nil || !eligible {
		return err
	}
	boxes, err := q.ListMeowfficerBoxes(ctx, commander)
	if err != nil || len(boxes) != 1 {
		return err
	}
	box := boxes[0]
	if box.BoxID != 1 || box.PoolID != 2 || box.BeginTime <= 0 || box.BeginTime > now || box.FinishTime < box.BeginTime {
		return nil
	}
	if err := q.SaveCatTutorial(ctx, box, now); err != nil {
		return err
	}
	return q.SetMeowfficerBoxTimes(ctx, db.SetMeowfficerBoxTimesParams{
		CommanderID: commander, BoxID: box.BoxID, BeginTime: box.BeginTime, FinishTime: box.BeginTime,
	})
}
