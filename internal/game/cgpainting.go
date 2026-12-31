package game

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// ownedCgPaintings loads the current selection and owned illustration ids.
// A missing row is the default state, not an error.
func ownedCgPaintings(ctx context.Context, queries *db.Queries, commanderID uint32) (uint32, []uint32, error) {
	row, err := queries.GetCgPainting(ctx, commanderID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	return row.CurrentID, row.Owned, nil
}

// addCgPainting records an owned illustration without changing the selected
// current illustration. Repeated grants are intentionally idempotent.
func (tx *Tx) addCgPainting(id uint32) error {
	_, owned, err := ownedCgPaintings(tx.ctx, tx.Queries, tx.commanderID)
	if err != nil {
		return err
	}
	if slices.Contains(owned, id) {
		return nil
	}
	owned = append(owned, id)
	return tx.SetCgPaintingsOwned(tx.ctx, db.SetCgPaintingsOwnedParams{
		CommanderID: tx.commanderID,
		Owned:       db.IDList(owned),
	})
}

// Player.Ctor reads the selected CG and all owned IDs from SC_11003.illus[1].
func cgPaintings(ctx context.Context, queries *db.Queries, commanderID uint32) ([]*protobuf.SKIN_ILLUS, error) {
	current, owned, err := ownedCgPaintings(ctx, queries, commanderID)
	if err != nil {
		return nil, err
	}
	if len(owned) == 0 {
		return nil, nil
	}
	// Fall back to the secretary if a stale selection is no longer owned.
	if current != 0 && !slices.Contains(owned, current) {
		current = 0
	}
	return []*protobuf.SKIN_ILLUS{{Id: proto.Uint32(current), IllusList: owned}}, nil
}

// handleChangeCgPainting answers CS_11036. Id 0 restores the default; every
// non-zero id must already be owned. Selection and ownership are separate SQL
// upserts so a selection change cannot erase the owned list.
func (game *Game) handleChangeCgPainting(client *connection.Client, req *protobuf.CS_11036) error {
	ctx := context.Background()
	err := game.DB.InTx(ctx, func(queries *db.Queries) error {
		_, owned, err := ownedCgPaintings(ctx, queries, client.CommanderID)
		if err != nil {
			return err
		}
		id := req.GetId()
		if id != 0 && !slices.Contains(owned, id) {
			return errRefused
		}
		return queries.SetCgPainting(ctx, db.SetCgPaintingParams{
			CommanderID: client.CommanderID,
			CurrentID:   id,
		})
	})
	return client.Send(&protobuf.SC_11037{Result: result(err)})
}
