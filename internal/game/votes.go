package game

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// The popularity election (view/vote, VoteProxy): stages of activity_vote
// (qualifiers, groups, repechage, finals, special votes), each run by an
// ACTIVITY_TYPE_VOTE activity whose config_id is the stage. Commanders cast
// votes with CS_11202 cmd 1 (VoteCommand, activityvote.go). 补丁 101: the votes
// cast are stored server-wide (db vote_tallies_v1) and the rankings are
// built from them.

// activity_vote row, what the ranking needs: the candidates of a stage are
// its group_data (ship groups or activity_vote_virtual_ship_data ids), or,
// when it has none, the ranks of earlier stages that rank_to_next sends to it
// ({stage, ranks} pairs). Neither field is read by the client.
type voteStageConfig struct {
	ID         uint32            `json:"id"`
	GroupData  []uint32          `json:"group_data"`
	RankToNext []json.RawMessage `json:"rank_to_next"`

	// 补丁 83: what the vote itself needs (activityvote.go)
	IsInGame            uint32          `json:"is_in_game"`
	TicketIDPeriod      uint32          `json:"ticket_id_period"`
	TicketPeriod        uint32          `json:"ticket_period"`
	TaskPeriod          json.RawMessage `json:"task_period"`
	PeriodReward        json.RawMessage `json:"period_reward"`
	PeriodRewardDisplay json.RawMessage `json:"period_reward_display"`
}

var (
	voteStageConfigs map[uint32]voteStageConfig

	// voteRankings is the ranking of each stage with no vote cast: its
	// candidates in data order. 补丁 101: it is also the order of the
	// candidates with as many votes (liveVoteRanking).
	voteRankings map[uint32][]uint32

	// 补丁 101: voteAdvances are the rank_to_next pairs by the stage they
	// come from, voteStageIDs the stages in id order
	voteAdvances map[uint32][]voteAdvance
	voteStageIDs []uint32
)

// voteAdvance is a rank_to_next pair: the stage the ranks go on to.
type voteAdvance struct {
	stage uint32
	ranks []uint32
}

func loadVoteData() error {
	if err := gamedata.Load("activity_vote", &voteStageConfigs)(); err != nil {
		return err
	}
	// the stages each stage's ranks go on to, by the stage they come from
	advances := map[uint32][]voteAdvance{}
	ids := make([]uint32, 0, len(voteStageConfigs))
	for id, stage := range voteStageConfigs {
		ids = append(ids, id)
		for _, raw := range stage.RankToNext {
			var pair []json.RawMessage
			if json.Unmarshal(raw, &pair) != nil || len(pair) != 2 {
				return gamedata.Missing("activity_vote", "%d rank_to_next %s", id, raw)
			}
			var next uint32
			var ranks []uint32
			if json.Unmarshal(pair[0], &next) != nil || json.Unmarshal(pair[1], &ranks) != nil {
				return gamedata.Missing("activity_vote", "%d rank_to_next %s", id, raw)
			}
			if next != 0 {
				advances[id] = append(advances[id], voteAdvance{next, ranks})
			}
		}
	}
	slices.Sort(ids)
	voteAdvances, voteStageIDs = advances, ids
	voteRankings = make(map[uint32][]uint32, len(ids))
	visiting := map[uint32]bool{}
	var rank func(id uint32) ([]uint32, error)
	rank = func(id uint32) ([]uint32, error) {
		if ranking, ok := voteRankings[id]; ok {
			return ranking, nil
		}
		if visiting[id] {
			return nil, fmt.Errorf("activity_vote %d: rank_to_next loops", id)
		}
		visiting[id] = true
		candidates, err := voteCandidates(id, rank)
		if err != nil {
			return nil, err
		}
		// no vote: the ranking is the candidates' order
		voteRankings[id] = candidates
		return candidates, nil
	}
	for _, id := range ids {
		if _, err := rank(id); err != nil {
			return err
		}
	}
	return nil
}

// voteCandidates are stage id's candidates: its group_data, or else the
// places rank_to_next sends to it of the earlier stages (in id order, each
// in the order rank_to_next lists the ranks), as rank ranks them.
func voteCandidates(id uint32, rank func(uint32) ([]uint32, error)) ([]uint32, error) {
	candidates := slices.Clone(voteStageConfigs[id].GroupData)
	if len(candidates) > 0 {
		return candidates, nil
	}
	for _, from := range voteStageIDs {
		for _, advance := range voteAdvances[from] {
			if advance.stage != id {
				continue
			}
			previous, err := rank(from)
			if err != nil {
				return nil, err
			}
			for _, place := range advance.ranks {
				if place >= 1 && int(place) <= len(previous) && !slices.Contains(candidates, previous[place-1]) {
					candidates = append(candidates, previous[place-1])
				}
			}
		}
	}
	return candidates, nil
}

// voteRanked is a candidate of a stage and the votes it got there.
type voteRanked struct {
	candidate, votes uint32
}

// liveVoteRanking is stage id's ranking from the votes stored (补丁 101): its
// candidates (the earlier stages' places themselves taken from the votes),
// most votes first, the ones with as many in voteRankings' order. Inferred:
// the real server's tie rule and when it settles a stage's ranks aren't
// known; the ranks are taken from the votes as they are now.
func liveVoteRanking(ctx context.Context, queries *db.Queries, id uint32) ([]voteRanked, error) {
	memo := map[uint32][]voteRanked{}
	var ranked func(id uint32) ([]voteRanked, error)
	ranked = func(id uint32) ([]voteRanked, error) {
		if ranking, ok := memo[id]; ok {
			return ranking, nil
		}
		candidates, err := voteCandidates(id, func(from uint32) ([]uint32, error) {
			previous, err := ranked(from)
			if err != nil {
				return nil, err
			}
			keys := make([]uint32, len(previous))
			for i, entry := range previous {
				keys[i] = entry.candidate
			}
			return keys, nil
		})
		if err != nil {
			return nil, err
		}
		tallies, err := queries.VoteTallies(ctx, id)
		if err != nil {
			return nil, err
		}
		order := map[uint32]int{}
		for i, candidate := range voteRankings[id] {
			order[candidate] = i
		}
		ranking := make([]voteRanked, len(candidates))
		for i, candidate := range candidates {
			ranking[i] = voteRanked{candidate, tallies[candidate]}
		}
		slices.SortStableFunc(ranking, func(a, b voteRanked) int {
			if c := cmp.Compare(b.votes, a.votes); c != 0 {
				return c
			}
			return cmp.Compare(order[a.candidate], order[b.candidate])
		})
		memo[id] = ranking
		return ranking, nil
	}
	return ranked(id)
}

// handleFetchVoteRank answers FetchVoteInfoCommand and FetchVoteRankCommand
// (controller/command/vote/, CS_17203): the ranking of stage type, the
// activity_vote id, as VoteGroup builds it (VoteProxy.Data2VoteShip,
// model/vo/vote): key is the ship group, or the
// activity_vote_virtual_ship_data id; value1 the total votes (shown once the
// stage closed), value2 the votes cast in game (shown and sorted on while it
// is open), value3 the web votes (stored, never shown). Out of the vote the
// client takes the list order as the ranks (VoteGroup.updateRankMap), so the
// list is best first. Belfast has no web vote: value3 is 0 and value1, the
// total, is the in-game votes (补丁 101, liveVoteRanking). 17203 was never
// captured: the reply is built from the Lua alone. An unknown stage gets an
// empty list (SC_17204 has no result).
func (game *Game) handleFetchVoteRank(client *connection.Client, req *protobuf.CS_17203) error {
	reply, err := voteRankReply(context.Background(), game.DB.Queries, req.GetType())
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// voteRankReply is handleFetchVoteRank's SC_17204 for stage.
func voteRankReply(ctx context.Context, queries *db.Queries, stage uint32) (*protobuf.SC_17204, error) {
	if _, ok := voteStageConfigs[stage]; !ok {
		return &protobuf.SC_17204{List: []*protobuf.MULKEYVALUE_P17{}}, nil
	}
	ranking, err := liveVoteRanking(ctx, queries, stage)
	if err != nil {
		return nil, err
	}
	reply := &protobuf.SC_17204{List: make([]*protobuf.MULKEYVALUE_P17, 0, len(ranking))}
	for _, entry := range ranking {
		reply.List = append(reply.List, &protobuf.MULKEYVALUE_P17{
			Key:    proto.Uint32(entry.candidate),
			Value1: proto.Uint32(entry.votes),
			Value2: proto.Uint32(entry.votes),
			Value3: proto.Uint32(0),
		})
	}
	return reply, nil
}
