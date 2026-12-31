package game

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 社区修复补丁 15 (2026-12-07): ACTIVITY_TYPE_PUZZLA (21), the picture puzzle
// events (activity_event_picturepuzzle, keyed by the activity id).
//
// Client (ActivityPuzzlePicecOPCommand, PuzzleActivity, Drop.lua, activity.lua),
// static: the activity's pieces are virtual items (virtual_type 1) listed in
// pickup_picturepuzzle (found by tapping in the page) and drop_picturepuzzle
// (dropped by stages). Dropping a piece adds it to data1_list. CS_11202:
//   cmd 2 ACTIVATE arg1 piece: the piece is in data1_list or is a pickup piece
//         and isn't in data2_list yet; data2_list += piece (the page shows the
//         piece's entry of `awards`, a pickup piece's index)
//   cmd 3 UNLOCK_TIP arg1 piece: not in data3_list; the hint cooldown has
//         passed (data2, a time); data3_list += piece, data2 = now + cd
//   cmd 1 COMPLETE: data1 must be 0, sets data1 = 1
//   cmd 4 EARN_EXTRA: data1 1 -> 2 (what it gives isn't in any table here)
//
// Done for rows with no auto finish (an auto finish's rule is unknown).
// 补丁 48 (2026-12-08): rows with a chapter (the April Fool pages, 5267 5879
// 50493...) are done too. Their chapter is a simulation battle
// (ActivityMediator.ON_SIMULATION_COMBAT -> GAME.BEGIN_STAGE system
// SYSTEM_SIMULATION -> BattleGateSimulation): it never talks to the server, the
// page runs it, then sends cmd 1 (data1 0 -> 1, data3 is the client's own flag)
// and, on the 2024 page, cmd 4 once data1 is 1. Nothing the server could check;
// cmd 4 only moves data1 to 2 (it has no reward in any table). data2_list and
// data3_list live in str_data1 (the client's page doesn't read that field).

const activityTypePuzzle = 21

type puzzleRow struct {
	ID         uint32          `json:"id"`
	CD         uint32          `json:"cd"`
	Chapter    uint32          `json:"chapter"`
	Pickup     []uint32        `json:"pickup_picturepuzzle"`
	Drop       []uint32        `json:"drop_picturepuzzle"`
	Awards     [][]uint32      `json:"awards"`
	AutoFinish json.RawMessage `json:"auto_finish_args"`
}

var (
	puzzleRows map[uint32]puzzleRow
	puzzleOn   bool
)

func loadPuzzleData() error {
	on, err := gamedata.Feature(gamedata.Load("activity_event_picturepuzzle", &puzzleRows))
	puzzleOn = on && err == nil
	return err
}

// puzzleOf is the puzzle row of an activity this implements.
func puzzleOf(config activityConfig) (puzzleRow, bool) {
	if !puzzleOn || config.Type != activityTypePuzzle {
		return puzzleRow{}, false
	}
	row, ok := puzzleRows[config.ID]
	auto := strings.TrimSpace(string(row.AutoFinish))
	if !ok || (auto != "" && auto != "[]" && auto != `""` && auto != "null") ||
		len(row.Pickup)+len(row.Drop) == 0 || (len(row.Awards) != 0 && len(row.Awards) != len(row.Pickup)) {
		return puzzleRow{}, false
	}
	return row, true
}

func (row puzzleRow) pieces() []uint32 { return append(slices.Clone(row.Pickup), row.Drop...) }

type puzzleLists struct {
	Activated []uint32 `json:"a,omitempty"`
	Hinted    []uint32 `json:"h,omitempty"`
}

func puzzleListsOf(state db.CommanderActivity) puzzleLists {
	var lists puzzleLists
	if state.StrData1 != "" {
		_ = json.Unmarshal([]byte(state.StrData1), &lists)
	}
	return lists
}

func (lists puzzleLists) store(state *db.CommanderActivity) {
	raw, _ := json.Marshal(lists)
	state.StrData1 = string(raw)
}

// puzzleInfo shows a puzzle's lists on the wire: data2_list and data3_list
// instead of the str_data1 they are kept in.
func puzzleInfo(info *protobuf.ACTIVITYINFO, config activityConfig, state db.CommanderActivity) {
	if _, ok := puzzleOf(config); !ok {
		return
	}
	lists := puzzleListsOf(state)
	info.StrData1 = nil
	info.Data2List, info.Data3List = lists.Activated, lists.Hinted
}

// recordPuzzlePiece adds a dropped piece (a virtual item of virtual_type 1) to
// data1_list of the running puzzles that have it (Drop.lua DROP_TYPE_VITEM).
func (tx *Tx) recordPuzzlePiece(item uint32) error {
	if !puzzleOn || vitemLinks[item].VirtualType != 1 {
		return nil
	}
	now := time.Now()
	var ids []uint32
	for id, config := range activitySnapshot().configs {
		if row, ok := puzzleOf(config); ok && slices.Contains(row.pieces(), item) {
			if link := vitemLinks[item].LinkID; link == 0 || link == id || activitySnapshot().configs[link].ID != 0 {
				ids = append(ids, id)
			}
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, id, now)
		if err != nil {
			return err
		}
		if !running {
			continue
		}
		state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, activitySnapshot().configs[id])
		if err != nil {
			return err
		}
		if slices.Contains(state.Data1List, item) {
			continue
		}
		state.Data1List = append(state.Data1List, item)
		if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
			return err
		}
	}
	return nil
}

// puzzleOperation answers CS_11202 of a puzzle activity.
func (game *Game) puzzleOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	row, ok := puzzleOf(config)
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if ok {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) error {
			state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
			if err != nil {
				return err
			}
			lists := puzzleListsOf(state)
			piece := req.GetArg1()
			switch req.GetCmd() {
			case 2: // activate
				pickupIndex := slices.Index(row.Pickup, piece)
				if slices.Contains(lists.Activated, piece) || (!slices.Contains(state.Data1List, piece) && pickupIndex < 0) || !slices.Contains(row.pieces(), piece) {
					return errRefused
				}
				lists.Activated = append(lists.Activated, piece)
				if pickupIndex >= 0 && pickupIndex < len(row.Awards) && len(row.Awards[pickupIndex]) == 3 {
					a := row.Awards[pickupIndex]
					reply.AwardList = []*protobuf.DROPINFO{dropInfo(a[0], a[1], a[2])}
					if err := tx.grantDrops(reply.AwardList); err != nil {
						return err
					}
				}
			case 3: // hint
				if slices.Contains(lists.Hinted, piece) || !slices.Contains(row.pieces(), piece) || int64(state.Data2) > now.Unix() {
					return errRefused
				}
				lists.Hinted = append(lists.Hinted, piece)
				state.Data2 = uint32(now.Unix()) + row.CD
			case 1: // complete: every piece activated, once
				if state.Data1 != 0 {
					return errRefused
				}
				for _, p := range row.pieces() {
					if !slices.Contains(lists.Activated, p) {
						return errRefused
					}
				}
				state.Data1 = 1
			case 4: // earn extra: after the complete, data1 1 -> 2 (no reward is known)
				if state.Data1 != 1 {
					return errRefused
				}
				state.Data1 = 2
			default:
				return errRefused
			}
			lists.store(&state)
			return tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
		})
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

