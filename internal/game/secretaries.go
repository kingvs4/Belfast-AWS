package game

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// maxSecretaries is the most secretaries a commander can set: the last
// gameset secretary_group_unlock [chapter, count] entry
// (PlayerVitaeShipsPage.GetSlotMaxCnt, the slots unlock with chapter clears).
var maxSecretaries = sync.OnceValues(func() (int, error) {
	var unlocks [][2]int
	if err := gamedata.GamesetDescription("secretary_group_unlock", &unlocks); err != nil {
		return 0, err
	}
	if len(unlocks) == 0 {
		return 1, nil
	}
	return unlocks[len(unlocks)-1][1], nil
})

// handleChangeSecretaries replaces the commander's secretaries
// (ChangePlayerIconCommand, CS_11011): character is the new list in order,
// key the ship id and value its phantom (ShipPhantom.UnpackMark). On result 0
// the client updates its own player and flag ships; SC_11003 character
// sends them back at login.
func (game *Game) handleChangeSecretaries(client *connection.Client, req *protobuf.CS_11011) error {
	ctx := context.Background()
	limit, err := maxSecretaries()
	if err != nil {
		return err
	}
	characters := req.GetCharacter()
	err = game.tx(ctx, client, func(tx *Tx) error {
		if len(characters) == 0 || len(characters) > limit {
			return errRefused
		}
		seen := map[[2]uint32]bool{} // ShipPhantom.PackMark
		for _, character := range characters {
			// the ship itself (0) or one of its unlocked skin shadows
			mark := [2]uint32{character.GetKey(), character.GetValue()}
			if seen[mark] {
				return errRefused
			}
			seen[mark] = true
			if _, err := tx.GetShip(ctx, db.GetShipParams{ID: character.GetKey(), CommanderID: client.CommanderID}); errors.Is(err, sql.ErrNoRows) {
				return errRefused
			} else if err != nil {
				return err
			}
			if ok, err := hasSkinShadow(ctx, tx.Queries, character.GetKey(), character.GetValue()); err != nil {
				return err
			} else if !ok {
				return errRefused
			}
		}
		if err := settleWinterSecretary(ctx, tx.Queries, client.CommanderID, time.Now(), characters[0].GetKey()); err != nil {
			return err
		}
		if err := tx.DeleteSecretaries(ctx, client.CommanderID); err != nil {
			return err
		}
		for i, character := range characters {
			if err := tx.SetSecretary(ctx, db.SetSecretaryParams{CommanderID: client.CommanderID, Position: uint32(i + 1), ShipID: character.GetKey(), PhantomID: character.GetValue()}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_11012{Result: result(err)})
}

// Game 92 owns a private list. Key zero records the settlement second and
// the first secretary at that point. Positive keys keep each ship's own
// remainder. Never transfer elapsed time when the secretary changes.
const (
	winterSecretaryPeriod = 6 * 60 * 60
	winterSecretaryCap    = 9000 // local passive cap, in hundredths
)

// settleWinterSecretary runs in the same transaction as the grant or
// switch. A zero next means keep the current secretary. This credits only
// the extra point per six hours, never a base rate outside the event.
func settleWinterSecretary(ctx context.Context, q *db.Queries, commander uint32, now time.Time, next uint32) error {
	grants, err := winterGameHistory(ctx, q, commander, winterWishGame, now)
	if err != nil {
		return err
	}
	// Every replacement settles the preceding benefit. Only the most
	// recent 145 interval can still have unsettled seconds.
	i := len(grants) - 1
	for i >= 0 && grants[i].id != 145 {
		i--
	}
	if i < 0 || grants[i].start > now.Unix() {
		return nil
	}
	start := grants[i].start
	end := start + winterLifetime
	if i+1 < len(grants) {
		end = min(end, grants[i+1].start)
	}
	rows, err := q.ListMiniGameValues(ctx, db.ListMiniGameValuesParams{CommanderID: commander, GameID: winterWishGame})
	if err != nil {
		return err
	}
	var cursor db.CommanderMinigameValue
	for _, row := range rows {
		if row.ListKey == winterLedgerVersion && row.Key == 0 {
			cursor = row
		}
	}
	until := min(now.Unix(), end)
	if int64(cursor.Value) > until || int64(cursor.Value) == end {
		return nil
	}
	secretaries, err := q.ListSecretaries(ctx, commander)
	if err != nil {
		return err
	}
	var current uint32
	for _, secretary := range secretaries {
		if secretary.ShipID != 0 {
			current = secretary.ShipID
			break
		}
	}
	if next == 0 {
		next = current
	}
	if int64(cursor.Value) == until && cursor.Value2 == next {
		return nil
	}
	// No retroactive grant for a missing checkpoint or a different ship.
	elapsed := until - max(start, int64(cursor.Value))
	if current != 0 && cursor.Value != 0 && cursor.Value2 == current && elapsed > 0 {
		if err := creditWinterSecretary(ctx, q, commander, current, uint32(elapsed), rows); err != nil {
			return err
		}
	}
	return q.SaveMiniGameValue(ctx, db.SaveMiniGameValueParams{
		CommanderID: commander, GameID: winterWishGame, ListKey: winterLedgerVersion,
		Value: uint32(until), Value2: next,
	})
}

func creditWinterSecretary(ctx context.Context, q *db.Queries, commander, id, seconds uint32, rows []db.CommanderMinigameValue) error {
	ship, err := q.GetShip(ctx, db.GetShipParams{CommanderID: commander, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ListKey == winterLedgerVersion && row.Key == id && row.Value < winterSecretaryPeriod {
			seconds += row.Value
		}
	}
	if points := seconds / winterSecretaryPeriod; points > 0 && ship.Intimacy < winterSecretaryCap {
		ship.Intimacy = min(winterSecretaryCap, ship.Intimacy+points*100)
		if err := saveShipBattleState(ctx, q, ship); err != nil {
			return err
		}
		if _, err := raiseShipGroup(ctx, q, ship); err != nil {
			return err
		}
	}
	if ship.Intimacy >= winterSecretaryCap {
		seconds = 0
	}
	return q.SaveMiniGameValue(ctx, db.SaveMiniGameValueParams{
		CommanderID: commander, GameID: winterWishGame, ListKey: winterLedgerVersion,
		Key: id, Value: seconds % winterSecretaryPeriod,
	})
}
