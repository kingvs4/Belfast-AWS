package game

import (
	"cmp"
	"context"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// permanentProgressList is the key-value list (commander_activity_key_values,
// item_key 0) a boss rush archive's progress is kept in: the activity is the
// archive's, value the progress the client last recorded.
const permanentProgressList = 4

// permanentProgress is what the commander recorded per boss rush archive, the
// SC_11210.progress the client's ActivityPermanentProxy reads at login
// (activityProgressList[key] = value).
func permanentProgress(ctx context.Context, queries *db.Queries, commanderID uint32) ([]*protobuf.KVDATA, error) {
	lists, err := activityKeyValues(ctx, queries, commanderID)
	if err != nil {
		return nil, err
	}
	var progress []*protobuf.KVDATA
	for activity, byList := range lists {
		for _, entry := range byList[permanentProgressList] {
			progress = append(progress, &protobuf.KVDATA{Key: proto.Uint32(activity), Value: proto.Uint32(entry.GetValue())})
		}
	}
	slices.SortFunc(progress, func(a, b *protobuf.KVDATA) int { return cmp.Compare(a.GetKey(), b.GetKey()) })
	return progress, nil
}

// handleRecordPermanentProgress answers RecordActivityPermanentProgressCommand
// (CS_11216): the client, leaving a boss rush archive of the War Archives
// (LevelRemasterView), records how far the commander got (act_id the archive's
// activity_task_permanent id, progress BossRushChapterRemasterHelper.GetProgress,
// never 0) and shows it again from SC_11210 at the next login. Only the best
// is kept. The field numbers are the client's (p11_pb.lua). Anything but a
// boss rush archive (activity_group 2000-2999), or a progress of 0, gets
// result 1.
func (game *Game) handleRecordPermanentProgress(client *connection.Client, req *protobuf.CS_11216) error {
	ctx := context.Background()
	err := game.tx(ctx, client, func(tx *Tx) error {
		return tx.recordPermanentProgress(req.GetActId(), req.GetProgress())
	})
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_11217{Result: result(err)})
}

// recordPermanentProgress keeps progress as the archive's best.
func (tx *Tx) recordPermanentProgress(id, progress uint32) error {
	if permanentType(id) != permanentTypeRemaster || progress == 0 {
		return errRefused
	}
	lists, err := activityKeyValues(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return err
	}
	best := uint32(0)
	for _, entry := range lists[id][permanentProgressList] {
		best = max(best, entry.GetValue())
	}
	if progress <= best {
		return nil
	}
	// AddActivityKeyValue adds to the stored value: the step up
	return tx.AddActivityKeyValue(tx.ctx, db.AddActivityKeyValueParams{
		CommanderID: tx.commanderID, ActivityID: id, ListKey: permanentProgressList, ItemKey: 0, Value: progress - best,
	})
}
