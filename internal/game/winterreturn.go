package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

const (
	winterReturnPage = 50680
	winterLoginPage  = 51692
	returnFirstTask  = 29080
	returnExtraTask  = 29087
	winterLoginFirst = 25697
	winterLoginLast  = 25699
)

// item_data_limted and acticity_id are the spellings used by Item:IsExpired.
// The expiry activity is separate from usage_arg[0], which extends the list.
type limitedItem struct {
	Activity uint32 `json:"acticity_id"`
}

var limitedItems map[uint32]limitedItem

func loadLimitedItems() error {
	var rows map[uint32]limitedItem
	_, err := gamedata.Feature(gamedata.Load("item_data_limted", &rows))
	limitedItems = rows
	return err
}

func exchangeTicketOpen(id uint32) bool {
	row, limited := limitedItems[id]
	if !limited {
		return id != 80402 && id != 80403
	}
	if row.Activity == 0 {
		return false
	}
	_, open := openActivity(row.Activity, time.Now())
	return open
}

func winterTaskPage(id uint32) uint32 {
	switch {
	case id >= returnFirstTask && id <= returnExtraTask:
		return winterReturnPage
	case id >= winterLoginFirst && id <= winterLoginLast:
		return winterLoginPage
	}
	return 0
}

// The return page issues the entire group at once. unlock_task controls
// claims, not when the seven tasks start counting. The login page instead
// uses the ordinary one-group-per-day layout.
func winterTaskSchedule(page activityConfig) [][]uint32 {
	if page.Type != activityTypeTaskList {
		return nil
	}
	days := taskListDays(page)
	if page.ID == winterLoginPage {
		if len(days) != 3 {
			return nil
		}
		for i, group := range days {
			if len(group) != 1 || group[0] != winterLoginFirst+uint32(i) {
				return nil
			}
		}
		return days
	}
	var schedule struct {
		Unlock [][]uint32 `json:"unlock_task"`
		Extra  uint32     `json:"extra_task"`
	}
	if page.ID != winterReturnPage || json.Unmarshal(page.ConfigClient, &schedule) != nil ||
		schedule.Extra != returnExtraTask || len(schedule.Unlock) != 7 ||
		len(days) != 1 || len(days[0]) != 8 || days[0][7] != returnExtraTask {
		return nil
	}
	for i, group := range schedule.Unlock {
		if len(group) != 1 || group[0] != returnFirstTask+uint32(i) || group[0] != days[0][i] {
			return nil
		}
	}
	extra := taskConfigs[returnExtraTask]
	if extra.SubType != taskSubCruiseWeek || extra.TargetNum != 7 || !slices.Equal(extra.target.ids, days[0][:7]) {
		return nil
	}
	return schedule.Unlock
}

func winterTaskSubmitted(ctx context.Context, q *db.Queries, commander, id uint32) (bool, error) {
	row, err := q.GetTask(ctx, db.GetTaskParams{CommanderID: commander, TaskID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return row.SubmitTime != 0, err
}

func scheduledClaimAllowed(ctx context.Context, q *db.Queries, commander, id uint32, now time.Time) (bool, error) {
	pageID := winterTaskPage(id)
	if pageID == 0 {
		return blackSunClaimAllowed(ctx, q, commander, id, now)
	}
	page, open := openActivity(pageID, now)
	if !open {
		return false, nil
	}
	days := winterTaskSchedule(page)
	if len(days) == 0 {
		return false, nil
	}
	state, err := activityState(ctx, q, commander, page)
	if err != nil {
		return false, err
	}
	start := state.Data1
	if start == 0 && !page.Time.Start.IsZero() {
		start = uint32(page.Time.Start.Unix())
	}
	due := taskListOpenDays(len(days), start, now)
	if pageID == winterLoginPage {
		return int(id-winterLoginFirst) < due, nil
	}
	for i, group := range days {
		if i >= due {
			return false, nil
		}
		if id == group[0] {
			return true, nil
		}
		if done, err := winterTaskSubmitted(ctx, q, commander, group[0]); err != nil || !done {
			return false, err
		}
	}
	return id == returnExtraTask, nil
}

// Reconcile only already accepted, unclaimed rows. A legacy 29087 counter
// alone is never proof that the commander submitted all seven tasks.
func syncWinterReturn(ctx context.Context, q *db.Queries, commander uint32, now time.Time) (*protobuf.SC_20002, error) {
	page, open := openActivity(winterReturnPage, now)
	if !open || len(winterTaskSchedule(page)) == 0 {
		return nil, nil
	}
	var changed *protobuf.SC_20002
	for _, id := range []uint32{returnFirstTask, returnExtraTask} {
		row, err := q.GetTask(ctx, db.GetTaskParams{CommanderID: commander, TaskID: id})
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if row.SubmitTime != 0 {
			continue
		}
		progress := uint32(1)
		if id == returnExtraTask {
			progress = 0
			for _, prior := range taskConfigs[id].target.ids {
				done, err := winterTaskSubmitted(ctx, q, commander, prior)
				if err != nil {
					return nil, err
				}
				if done {
					progress++
				}
			}
		}
		if row.Progress == progress {
			continue
		}
		if err := q.SetTaskProgress(ctx, db.SetTaskProgressParams{CommanderID: commander, TaskID: id, Progress: progress}); err != nil {
			return nil, err
		}
		if changed == nil {
			changed = &protobuf.SC_20002{}
		}
		changed.Info = append(changed.Info, &protobuf.TASK_PROGRESS{Id: proto.Uint32(id), Progress: proto.Uint32(progress)})
	}
	return changed, nil
}

// Resolve the winter and Black Sun placeholders once, inside the claim transaction.
// The wallet, inventory and reply must agree on what was actually awarded.
func winterTaskDrops(id uint32, rows [][]uint32, now time.Time) ([]*protobuf.DROPINFO, error) {
	if len(rows) != 1 || len(rows[0]) != 3 || rows[0][2] == 0 {
		return nil, errRefused
	}
	kind, item, count := rows[0][0], rows[0][1], rows[0][2]
	switch id {
	case returnFirstTask:
		link := vitemLinks[item]
		page, open := openActivity(link.LinkID, now)
		coupon, ok := skinCouponOf(page)
		if kind != dropTypeVItem || item != 69986 || link.LinkID != 50681 || !open || !ok || coupon.ItemID != item {
			return nil, errRefused
		}
	case returnExtraTask:
		if kind != dropTypeItem || item != 80403 || !exchangeTicketOpen(item) {
			return nil, errRefused
		}
	}
	// Black Sun lists its mystery packs as type 8. DropTrans requires
	// type 0 virtual items for that wire type, but these rows are 98/99.
	// Resolve the same IDs as the type 2 placeholders on the return page.
	mystery := blackSunTask(id) && kind == dropTypeVItem
	if mystery {
		switch item {
		case 54049, 54015, 54033, 54006:
			kind = dropTypeItem
		default:
			return nil, errRefused
		}
	}
	drops := resolveContent(nil, kind, item, count)
	if len(drops) == 0 {
		return nil, errRefused
	}
	var units uint64
	for _, drop := range drops {
		if !storableDrop(drop.GetType(), drop.GetId()) {
			return nil, errRefused
		}
		if mystery && (drop.GetType() != dropTypeItem || drop.GetId() == item || drop.GetNumber() == 0) {
			return nil, errRefused
		}
		units += uint64(drop.GetNumber())
	}
	if mystery && units != uint64(count) {
		return nil, errRefused
	}
	return drops, nil
}
