package game

import (
	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Requests the client sends whose feature belfast doesn't have (nothing it
// could keep: no state, table or sibling request to build it on). They get
// result 1 so the client shows its error and stops waiting, rather than the
// request going unanswered. Their request messages have no fields: no
// reference gives their numbers, and the handlers read none. The reply's
// result is field 1 as in every other reply.

// handleIslandSendRoleDress answers IslandSendRoleDressCommand (CS_21615:
// ship_id, dress_id, a dress item given to an island character). The server
// has no per-character owned-outfit state to take it into: PB_ISLAND_SHIP
// holds none, and the stock only counts the items (ShipSys.HadDress).
func (game *Game) handleIslandSendRoleDress(client *connection.Client, req *protobuf.CS_21615) error {
	return client.Send(&protobuf.SC_21616{Result: result(errRefused)})
}

// handleStartToLearn answers StartToLearnCommand (CS_22002: students), the
// Naval Academy's old classroom course. The server keeps no course
// (SC_22001's class is empty) and no table gives its proficiency / exp rules.
func (game *Game) handleStartToLearn(client *connection.Client, req *protobuf.CS_22002) error {
	return client.Send(&protobuf.SC_22003{Result: result(errRefused)})
}

// handleEndToLearn answers EndToLearnCommand (CS_22004, type 0): ends the
// classroom course, see handleStartToLearn.
func (game *Game) handleEndToLearn(client *connection.Client, req *protobuf.CS_22004) error {
	return client.Send(&protobuf.SC_22005{Result: result(errRefused)})
}

// handleEndSoloGame answers IslandEndSoloGameCommand (CS_23111), the end of
// a Cheater's Tavern game against bots. Its start (CS_23109, bot_num) isn't
// answered either, so no solo game is ever running to end.
func (game *Game) handleEndSoloGame(client *connection.Client, req *protobuf.CS_23111) error {
	return client.Send(&protobuf.SC_23112{Result: result(errRefused)})
}
