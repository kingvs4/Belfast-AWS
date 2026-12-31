package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 46 (2026-12-08): ACTIVITY_TYPE_CASTLE (106, 5055), the 2023
// "飓风与青春之泉" dice-and-story board.
//
// Client, static (CastleMainScene, CastleActivityCommand, CastleMainMediator):
//   config_data = {first story, dice item, {{{main}, {bad, good}} x 8}}: per
//   act a main story and two endings, the scene lists them main, [2][2], [2][1]
//   (24 stories; the second of each three is the "bad end", IsBadEnd). data1 is
//   the story to explore next (0 before the first one), data2 the dice held
//   ("探索之骰" 59496, a virtual item the page-5053 PT gives).
//   CS_11202 cmd 3 arg1 = the first story: first start, the client plays it and
//   shows 59496 x1 as an award (the server gives it). cmd 2 arg1 = the story
//   played: number[1] is the story to explore next. cmd 1: a roll, number[1] the
//   d100 (<= 5 great success, <= 50 success, <= 94 failure, else great failure)
//   and number[2] the story to explore (data1); the client takes one die off
//   data2 on a success and the scene shows one off for a failure's bad end, the
//   next refresh (cmd 2 arg1 0) reading the server's count: a roll costs a die.
// What the client does not say: what a roll leads to. Read from the layout
// (MAP_POS puts an act's good end in the room of the next act's main story, its
// bad end in a room of its own) as: after an act's main story, a success leads
// to its good end, a failure to its bad end, and from a bad end you roll again;
// the good end is followed by the next act's main story. The d100 is uniform
// in this implementation. The client displays the character cards
// independently of the server roll.

const (
	activityTypeCastle = 106
	castleDice         = 59496 // 探索之骰
)

// castleStories reads config_data[2] as the client lists them: per act the
// main story, the bad end ([2][2]) and the good end ([2][1]).
func castleStories(config activityConfig) (first uint32, stories []uint32, ok bool) {
	if config.Type != activityTypeCastle {
		return 0, nil, false
	}
	var data []json.RawMessage
	if json.Unmarshal(config.ConfigData, &data) != nil || len(data) < 3 {
		return 0, nil, false
	}
	var acts [][][]uint32
	if json.Unmarshal(data[0], &first) != nil || json.Unmarshal(data[2], &acts) != nil {
		return 0, nil, false
	}
	for _, act := range acts {
		if len(act) != 2 || len(act[0]) < 1 || len(act[1]) < 2 {
			return 0, nil, false
		}
		stories = append(stories, act[0][0], act[1][1], act[1][0])
	}
	return first, stories, len(stories) > 0
}

// castleRoll is the d100 of a roll, 1..100; a variable for the tests
var castleRoll = func() uint32 { return uint32(rand.IntN(100)) + 1 }

// castleNext is the story to explore after a roll or after playing story,
// given the stories in the client's order; ok is false for a story that is
// not the one to explore now.
func castleNext(stories []uint32, current uint32, success bool, rolled bool) uint32 {
	i := slices.Index(stories, current)
	if i < 0 {
		return 0
	}
	switch i % 3 {
	case 0: // a main story: the roll decides
		if !rolled {
			return current
		}
		if success {
			return stories[i+2]
		}
		return stories[i+1]
	case 1: // a bad end: roll again
		if !rolled {
			return current
		}
		if success {
			return stories[i+1]
		}
		return current
	}
	// a good end: the next act's main story, none after the last
	if rolled {
		return 0
	}
	if i+1 < len(stories) {
		return stories[i+1]
	}
	return current
}

// castleDiceHeld is a castle page's data2: the dice in the wallet.
func castleDiceHeld(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (uint32, bool, error) {
	if config.Type != activityTypeCastle {
		return 0, false, nil
	}
	amount, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: castleDice})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	return amount, true, nil
}

func (game *Game) castleOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		numbers, err := tx.castleApply(config, req)
		reply.Number = numbers
		return err
	})
	if refused(err) || errors.Is(err, ErrNotEnough) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// castleApply does the operation and returns the reply's number list.
func (tx *Tx) castleApply(config activityConfig, req *protobuf.CS_11202) ([]uint32, error) {
	first, stories, ok := castleStories(config)
	if !ok {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	switch req.GetCmd() {
	case 3: // the first story: the first dice, and the first act's story to explore
		if state.Data1 != 0 || req.GetArg1() != first {
			return nil, errRefused
		}
		state.Data1 = stories[0]
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return nil, err
		}
		return nil, tx.grantDrops([]*protobuf.DROPINFO{dropInfo(dropTypeVItem, castleDice, 1)})
	case 2:
		story := req.GetArg1()
		if story == 0 {
			return nil, nil // the page's refresh
		}
		if state.Data1 == 0 {
			return nil, errRefused
		}
		if story != state.Data1 {
			// 补丁 80: a story before data1 in the client's order (the bad end a
			// success skipped: CastleMainScene lists every unplayed story up to
			// data1 as explorable, PlayStory sends cmd 2 for it, and the act's
			// 5054 task needs all 3 stories). data1 stays; the client sets
			// data1 = number[1].
			at, current := slices.Index(stories, story), slices.Index(stories, state.Data1)
			if at < 0 || current < 0 || at > current {
				return nil, errRefused
			}
			return []uint32{state.Data1}, nil
		}
		state.Data1 = castleNext(stories, story, false, false)
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return nil, err
		}
		return []uint32{state.Data1}, nil
	case 1:
		next := castleNext(stories, state.Data1, true, true)
		if state.Data1 == 0 || slices.Index(stories, state.Data1)%3 == 2 || next == 0 {
			return nil, errRefused
		}
		if err := tx.SpendVirtualCounter(castleDice, 1); err != nil {
			return nil, err
		}
		roll := castleRoll()
		if roll > 50 {
			next = castleNext(stories, state.Data1, false, true)
		}
		state.Data1 = next
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return nil, err
		}
		return []uint32{roll, next}, nil
	}
	return nil, errRefused
}
