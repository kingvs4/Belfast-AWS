package game

import (
	"context"
	"slices"
	"testing"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// Patch 145: the emojis got (emoji.go): DROP_TYPE_EMOJI drops are kept as
// attire_frames rows of drop type 17 and SC_11602.emoji_list lists those of
// achieve 1 (EmojiInfoRequestCommand keeps no other). SC_11602 can't be read:
// what is checked is ownedEmojis, the list handleEmojiInfo sends. 247 and 248
// are mini_game 76's emoji drops (achieve 1); the achieve 0 one is the
// smallest of the data.

func em145Fixture(t *testing.T) (*Game, *connection.Client, *connection.Client, uint32) {
	t.Helper()
	g, players := plainFixture(t, 45101, 45102)
	must(t, loadEmojiData())
	must(t, loadAttireData())
	for _, id := range []uint32{247, 248} {
		if !knownEmoji(id) || emojiTemplates[id].Achieve != 1 {
			t.Fatalf("%d: known %v achieve %d", id, knownEmoji(id), emojiTemplates[id].Achieve)
		}
	}
	if knownEmoji(999999) {
		t.Fatal("999999 is an emoji")
	}
	var plain uint32
	for id, emoji := range emojiTemplates {
		if emoji.Achieve == 0 && (plain == 0 || id < plain) {
			plain = id
		}
	}
	if plain == 0 {
		t.Fatal("no achieve 0 emoji")
	}
	return g, &connection.Client{CommanderID: players[0].ID}, &connection.Client{CommanderID: players[1].ID}, plain
}

func em145Drop(t *testing.T, g *Game, c *connection.Client, ids ...uint32) {
	t.Helper()
	var drops []*protobuf.DROPINFO
	for _, id := range ids {
		drops = append(drops, dropInfo(dropTypeEmoji, id, 1))
	}
	must(t, g.tx(context.Background(), c, func(tx *Tx) error {
		return tx.grantDrops(drops)
	}))
}

func em145Want(t *testing.T, g *Game, c *connection.Client, what string, want ...uint32) {
	t.Helper()
	if want == nil {
		want = []uint32{}
	}
	got, err := ownedEmojis(context.Background(), g.DB.Queries, c.CommanderID)
	must(t, err)
	if !slices.Equal(got, want) {
		t.Fatalf("%s: emoji_list %v, want %v", what, got, want)
	}
}

func em145Has(t *testing.T, g *Game, c *connection.Client, id uint32) bool {
	t.Helper()
	has, err := g.DB.HasAttireFrame(context.Background(), db.HasAttireFrameParams{CommanderID: c.CommanderID, DropType: dropTypeEmoji, FrameID: id})
	must(t, err)
	return has
}

func TestEmoji145Drops(t *testing.T) {
	g, c, other, plain := em145Fixture(t)
	em145Want(t, g, c, "before")

	em145Drop(t, g, c, 247)
	em145Want(t, g, c, "247", 247)
	if !em145Has(t, g, c, 247) {
		t.Fatal("247 not stored")
	}

	// again, with 248: kept once, in id order
	em145Drop(t, g, c, 248, 247)
	em145Want(t, g, c, "248 and 247 again", 247, 248)

	// achieve 0: stored, not listed (the client wouldn't take it)
	em145Drop(t, g, c, plain)
	if !em145Has(t, g, c, plain) {
		t.Fatalf("%d not stored", plain)
	}
	em145Want(t, g, c, "achieve 0", 247, 248)

	// no such emoji: only logged
	em145Drop(t, g, c, 999999)
	if em145Has(t, g, c, 999999) {
		t.Fatal("999999 stored")
	}
	em145Want(t, g, c, "unknown", 247, 248)

	// the other commander has none
	em145Want(t, g, other, "other")
}

func TestEmoji145Info(t *testing.T) {
	g, c, other, _ := em145Fixture(t)
	type0 := uint32(0)
	req := &protobuf.CS_11601{Type: &type0}
	must(t, g.handleEmojiInfo(c, req))
	em145Drop(t, g, c, 248)
	must(t, g.handleEmojiInfo(c, req))
	must(t, g.handleEmojiInfo(other, req))
	em145Want(t, g, c, "after 248", 248)
}

// the emojis aren't frames, wallpapers or combat UIs: SC_11003 and the
// archives' frame list don't change.
func TestEmoji145NotAttire(t *testing.T) {
	g, c, _, plain := em145Fixture(t)
	em145Drop(t, g, c, 247, 248, plain)
	ctx := context.Background()
	owned, err := attireFrames(ctx, g.DB.Queries, c.CommanderID)
	must(t, err)
	if len(owned.icons)+len(owned.chats)+len(owned.combatUIs)+len(owned.covers) != 0 {
		t.Fatalf("attire %+v", owned)
	}
	frames, err := g.AdminArchiveFrames(ctx, c.CommanderID)
	must(t, err)
	if len(frames) != 0 {
		t.Fatalf("archive frames %+v", frames)
	}
	if ok, _ := ownsAttire(ctx, g.DB.Queries, c.CommanderID, dropTypeChatFrame, 247); ok {
		t.Fatal("emoji 247 owned as chat frame 247")
	}
	// nor is a frame an emoji: chat frame 33 (33 is also an achieve 1 emoji's id)
	must(t, g.DB.AddAttireFrame(ctx, db.AddAttireFrameParams{CommanderID: c.CommanderID, DropType: dropTypeChatFrame, FrameID: 33}))
	em145Want(t, g, c, "chat frame 33", 247, 248)
}
