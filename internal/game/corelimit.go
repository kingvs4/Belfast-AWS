package game

import (
	"context"
	"slices"
	"time"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Activity 0 holds non-event limits. The list is the linked bag item,
// the key is the server's calendar month. Old stock includes uncapped
// rewards and spending, so only recorded grants count towards the cap.
func monthlySpecializedCores(ctx context.Context, queries *db.Queries, commanderID, month uint32) (uint32, error) {
	rows, err := queries.ListActivityKeyValues(ctx, commanderID)
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if row.ActivityID == 0 && row.ListKey == itemSpecializedCore && row.ItemKey == month {
			return row.Value, nil
		}
	}
	return 0, nil
}

func isSpecializedCore(drop *protobuf.DROPINFO) bool {
	return drop.GetType() == dropTypeVItem && drop.GetId() == vitemSpecializedCore
}

// Virtual type 20 consumes the remaining allowance in drop order. A direct
// item reward of the same linked item bypasses the counter (Drop.AddItem).
func (tx *Tx) limitSpecializedCores(drops []*protobuf.DROPINFO, now time.Time) ([]*protobuf.DROPINFO, error) {
	first := slices.IndexFunc(drops, isSpecializedCore)
	if first < 0 {
		return drops, nil
	}
	month := monthKey(now)
	used, err := monthlySpecializedCores(tx.ctx, tx.Queries, tx.commanderID, month)
	if err != nil {
		return nil, err
	}
	limit := specializedCoreCap[1]
	remaining := limit - min(used, limit)
	granted := make([]*protobuf.DROPINFO, first, len(drops))
	copy(granted, drops[:first])
	var total uint32
	for _, drop := range drops[first:] {
		if !isSpecializedCore(drop) {
			granted = append(granted, drop)
			continue
		}
		count := min(drop.GetNumber(), remaining-total)
		if count > 0 {
			granted = append(granted, dropInfo(dropTypeVItem, vitemSpecializedCore, count))
			total += count
		}
	}
	if total > 0 {
		err = tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
			CommanderID: tx.commanderID, ActivityID: 0, ListKey: itemSpecializedCore, ItemKey: month, Value: total,
		})
	}
	return granted, err
}
