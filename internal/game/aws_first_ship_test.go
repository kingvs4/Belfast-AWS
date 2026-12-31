package game

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestFirstShipLockSetting(t *testing.T) {
	g, player, _ := fullManualFixture(t)
	ctx := t.Context()
	client := &connection.Client{CommanderID: player.ID}
	const flag = 1000011
	add := func(templates ...uint32) []*protobuf.SHIPINFO {
		t.Helper()
		var list []*protobuf.SHIPINFO
		_, _, err := g.commit(ctx, player.ID, func(tx *Tx) error {
			for _, template := range templates {
				ship, err := tx.AddShip(template)
				if err != nil {
					return err
				}
				list = append(list, ship)
			}
			return nil
		})
		must(t, err)
		return list
	}
	check := func(info *protobuf.SHIPINFO, lock uint32, intimacy uint32) {
		t.Helper()
		row, err := g.DB.GetShip(ctx, db.GetShipParams{CommanderID: player.ID, ID: info.GetId()})
		must(t, err)
		if info.GetIsLocked() != lock || row.IsLocked != (lock == 1) || info.GetIntimacy() != intimacy || row.Intimacy != intimacy {
			t.Fatalf("template %d: reply lock=%d intimacy=%d, stored lock=%v intimacy=%d", row.TemplateID, info.GetIsLocked(), info.GetIntimacy(), row.IsLocked, row.Intimacy)
		}
	}
	check(add(702131)[0], 0, 5000)
	must(t, g.handleCommonFlag(client, &protobuf.CS_11019{FlagId: proto.Uint32(flag)}))
	batch := add(705101, 705102, 801101)
	check(batch[0], 1, 5000)
	check(batch[1], 0, 5000)
	check(batch[2], 1, 8100)
	// Retire the only copy. Acquisition history must still suppress locking.
	must(t, g.DB.DeleteShip(ctx, db.DeleteShipParams{CommanderID: player.ID, ID: batch[2].GetId()}))
	check(add(801101)[0], 0, 8100)
	// An older save can have a ship in the dock but no archive entry.
	old := NewShip(player.ID, 101171)
	old.Intimacy = 6700
	stored, err := g.DB.CreateShip(ctx, old)
	must(t, err)
	check(add(101171)[0], 0, 5000)
	check(shipInfo(stored), 0, 6700)
	must(t, g.handleCancelCommonFlag(client, &protobuf.CS_11021{FlagId: proto.Uint32(flag)}))
	check(add(705111)[0], 0, 5000)
	check(batch[0], 1, 5000)
}
