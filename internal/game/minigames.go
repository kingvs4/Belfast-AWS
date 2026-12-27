package game

import (
	"context"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// handleAppreciationVersion takes the gallery / music version the client
// reports while building the player (Player.Ctor); it expects no reply.
func (game *Game) handleAppreciationVersion(client *connection.Client, req *protobuf.CS_15300) error {
	return nil
}

// handleEmojiInfo answers EmojiInfoRequestCommand (CS_11601 type 0, at
// login): the emojis got from drops (ownedEmojis, emoji.go, 补丁 145).
func (game *Game) handleEmojiInfo(client *connection.Client, req *protobuf.CS_11601) error {
	list, err := ownedEmojis(context.Background(), game.DB.Queries, client.CommanderID)
	if err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11602{EmojiList: list})
}
