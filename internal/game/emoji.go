package game

import (
	"context"

	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
)

// Patch 145: the emojis a commander got (const.lua DROP_TYPE_EMOJI 17, e.g.
// mini_game 76's drops [17, 247, 1] and [17, 248, 1]). The client adds one
// itself when it drops (Drop's DROP_TYPE_EMOJI case: EmojiProxy.addNewEmojiID;
// the "new" marks stay in its PlayerPrefs) and asks for them all at login
// (EmojiInfoRequestCommand: CS_11601 type 0, SC_11602.emoji_list, of which it
// keeps the emoji_template rows of achieve 1). They are kept for good as
// attire_frames rows of their drop type, like the wallpapers and combat UIs.
const dropTypeEmoji = 17

// emojiConfig is an emoji_template row: achieve 1 is an emoji got from a
// drop, the only ones the client takes from SC_11602.
type emojiConfig struct {
	Achieve uint32 `json:"achieve"`
}

var emojiTemplates map[uint32]emojiConfig // emoji_template

func loadEmojiData() error {
	return gamedata.LoadAll(
		gamedata.Load("emoji_template", &emojiTemplates),
	)
}

// knownEmoji tells whether id is an emoji_template emoji.
func knownEmoji(id uint32) bool {
	_, ok := emojiTemplates[id]
	return ok
}

// addEmoji stores an emoji drop for good (once: a second drop of it changes
// nothing, as EmojiProxy.addNewEmojiID ignores one it has).
func (tx *Tx) addEmoji(id uint32) error {
	return tx.AddAttireFrame(tx.ctx, db.AddAttireFrameParams{CommanderID: tx.commanderID, DropType: dropTypeEmoji, FrameID: id})
}

// ownedEmojis is SC_11602.emoji_list: the emojis got, in id order, those of
// achieve 1 only (the client drops the rest, EmojiInfoRequestCommand).
func ownedEmojis(ctx context.Context, queries *db.Queries, commanderID uint32) ([]uint32, error) {
	frames, err := queries.ListAttireFrames(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	list := []uint32{}
	for _, frame := range frames {
		if frame.DropType == dropTypeEmoji && emojiTemplates[frame.FrameID].Achieve == 1 {
			list = append(list, frame.FrameID)
		}
	}
	return list, nil
}
