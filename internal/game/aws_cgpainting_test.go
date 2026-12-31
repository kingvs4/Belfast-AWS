package game

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestCgPaintingSelectionAndOwnership(t *testing.T) {
	game, player, _ := fullManualFixture(t)
	client := &connection.Client{CommanderID: player.ID}
	ctx := t.Context()

	current, owned, err := ownedCgPaintings(ctx, game.DB.Queries, player.ID)
	must(t, err)
	if current != 0 || len(owned) != 0 {
		t.Fatalf("default CG state = %d %v", current, owned)
	}

	must(t, game.DB.SetCgPaintingsOwned(ctx, db.SetCgPaintingsOwnedParams{
		CommanderID: player.ID,
		Owned:       db.IDList{42},
	}))
	must(t, game.handleChangeCgPainting(client, &protobuf.CS_11036{Id: proto.Uint32(42)}))
	row, err := game.DB.GetCgPainting(ctx, player.ID)
	must(t, err)
	if row.CurrentID != 42 || !slices.Equal([]uint32(row.Owned), []uint32{42}) {
		t.Fatalf("selected CG row = %+v", row)
	}

	selected, err := cgPaintings(ctx, game.DB.Queries, player.ID)
	must(t, err)
	if len(selected) != 1 || selected[0].GetId() != 42 {
		t.Fatalf("selected CG at login = %v", selected)
	}

	// Clearing the selection is allowed and must preserve ownership.
	must(t, game.handleChangeCgPainting(client, &protobuf.CS_11036{Id: proto.Uint32(0)}))
	row, err = game.DB.GetCgPainting(ctx, player.ID)
	must(t, err)
	if row.CurrentID != 0 || !slices.Equal([]uint32(row.Owned), []uint32{42}) {
		t.Fatalf("cleared CG row = %+v", row)
	}

	// An unowned selection is refused without changing either column.
	must(t, game.handleChangeCgPainting(client, &protobuf.CS_11036{Id: proto.Uint32(99)}))
	row, err = game.DB.GetCgPainting(ctx, player.ID)
	must(t, err)
	if row.CurrentID != 0 || !slices.Equal([]uint32(row.Owned), []uint32{42}) {
		t.Fatalf("refused CG changed row = %+v", row)
	}
	rollbackErr := game.DB.InTx(ctx, func(queries *db.Queries) error {
		if err := queries.SetCgPainting(ctx, db.SetCgPaintingParams{CommanderID: player.ID, CurrentID: 42}); err != nil {
			return err
		}
		return errors.New("intentional CG rollback")
	})
	if rollbackErr == nil {
		t.Fatal("CG transaction unexpectedly committed")
	}
	row, err = game.DB.GetCgPainting(ctx, player.ID)
	must(t, err)
	if row.CurrentID != 0 || !slices.Equal([]uint32(row.Owned), []uint32{42}) {
		t.Fatalf("CG rollback changed row = %+v", row)
	}

	tx := newTx(ctx, game.DB.Queries, player.ID)
	must(t, tx.addCgPainting(42))
	must(t, tx.addCgPainting(43))
	row, err = game.DB.GetCgPainting(ctx, player.ID)
	must(t, err)
	if row.CurrentID != 0 || !slices.Equal([]uint32(row.Owned), []uint32{42, 43}) {
		t.Fatalf("added CG row = %+v", row)
	}

	illus, err := cgPaintings(ctx, game.DB.Queries, player.ID)
	must(t, err)
	if len(illus) != 1 || illus[0].Id == nil || illus[0].GetId() != 0 || !slices.Equal(illus[0].GetIllusList(), []uint32{42, 43}) {
		t.Fatalf("login CG payload = %v", illus)
	}
	must(t, game.handleChangeCgPainting(client, &protobuf.CS_11036{Id: proto.Uint32(43)}))
	ships, err := game.DB.ListShipsByCommander(ctx, player.ID)
	must(t, err)
	info, err := game.playerInfo(ctx, player, ships)
	must(t, err)
	if len(info.GetIllus()) != 1 || info.GetIllus()[0].GetId() != 43 || !slices.Equal(info.GetIllus()[0].GetIllusList(), []uint32{42, 43}) {
		t.Fatalf("playerInfo CG payload = %v", info.GetIllus())
	}
	// p11.skin_illus has required uint32 id = 1 and repeated uint32 illus_list = 2.
	entry, err := proto.Marshal(info.GetIllus()[0])
	must(t, err)
	if !slices.Equal(entry, []byte{8, 43, 16, 42, 16, 43}) {
		t.Fatalf("skin_illus wire = %x", entry)
	}
	wire, err := (proto.MarshalOptions{AllowPartial: true}).Marshal(info)
	must(t, err)
	decoded := new(protobuf.SC_11003)
	must(t, (proto.UnmarshalOptions{AllowPartial: true}).Unmarshal(wire, decoded))
	if len(decoded.GetIllus()) != 1 || decoded.GetIllus()[0].GetId() != 43 || !slices.Equal(decoded.GetIllus()[0].GetIllusList(), []uint32{42, 43}) {
		t.Fatalf("round-tripped CG payload = %v", decoded.GetIllus())
	}

	must(t, game.DB.SetCgPainting(ctx, db.SetCgPaintingParams{CommanderID: player.ID, CurrentID: 99}))
	stale, err := cgPaintings(ctx, game.DB.Queries, player.ID)
	must(t, err)
	if len(stale) != 1 || stale[0].GetId() != 0 || !slices.Equal(stale[0].GetIllusList(), []uint32{42, 43}) {
		t.Fatalf("stale selection at login = %v", stale)
	}
	row, err = game.DB.GetCgPainting(ctx, player.ID)
	must(t, err)
	if row.CurrentID != 99 {
		t.Fatal("loading the login payload modified the saved selection")
	}
}
