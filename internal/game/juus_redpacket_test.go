package game

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/protobuf"

	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/region"
)

func loadCNJuusForTest(t *testing.T) {
	t.Helper()
	previousRegion := region.Current()
	topics, packets, chats := juusTopicConfigs, juusRedPackets, juusChatConfigs
	posts, replies := juusPosts, juusOptionReplies
	t.Cleanup(func() {
		juusTopicConfigs, juusRedPackets, juusChatConfigs = topics, packets, chats
		juusPosts, juusOptionReplies = posts, replies
		if err := region.Set(previousRegion); err != nil {
			t.Error(err)
		}
	})
	if err := region.Set("CN"); err != nil {
		t.Fatal(err)
	}
	if err := loadJuusData(); err != nil {
		t.Fatal(err)
	}
}

func TestJuusRedPacketMapping(t *testing.T) {
	loadCNJuusForTest(t)
	words, err := gamedata.Table[juusWordConfig]("activity_ins_chat_language")
	if err != nil {
		t.Fatal(err)
	}

	var redPackets, mappedRedPackets, emojis, mappedEmojis int
	for id, word := range words {
		_, mapped := juusRedPackets[id]
		switch word.Type {
		case 3:
			redPackets++
			if mapped {
				mappedRedPackets++
			}
		case 4:
			emojis++
			if mapped {
				mappedEmojis++
			}
		default:
			if mapped {
				t.Errorf("word %d of type %d entered the red packet map", id, word.Type)
			}
		}
	}
	if redPackets != 6 || mappedRedPackets != redPackets || emojis != 578 || mappedEmojis != 0 || len(juusRedPackets) != 6 {
		t.Fatalf("mapped %d/%d type 3 words and %d/%d type 4 words, total %d; want 6/6 and 0/578, total 6",
			mappedRedPackets, redPackets, mappedEmojis, emojis, len(juusRedPackets))
	}
}

func TestJuusRedPacketMappingRejectsOtherTypes(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "CN", "ShareCfg")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	tables := map[string]string{
		"activity_ins_chat_group":          `{"1":{"ship_group":1}}`,
		"activity_ins_ship_group_template": `{"1":{"type":1}}`,
		"activity_ins_chat_language": `{
			"1":{"type":1,"param":"7"},
			"2":{"type":2,"param":"7"},
			"3":{"type":3,"param":7},
			"4":{"type":4,"param":"7"},
			"5":{"type":5,"param":"7"}
		}`,
		"activity_ins_redpackage": `{"7":{"content":[1,1,10]}}`,
	}
	for name, rows := range tables {
		if err := os.WriteFile(filepath.Join(cfg, name+".json"), []byte(rows), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BELFAST_DATA", dir)
	loadCNJuusForTest(t)
	if len(juusRedPackets) != 1 || !slices.Equal(juusRedPackets[3], []uint32{1, 1, 10}) {
		t.Fatalf("red packet map = %v, want only type 3 word with packet 7's content", juusRedPackets)
	}
}

func TestJuusRedPacketClaim(t *testing.T) {
	loadCNJuusForTest(t)
	game, players := plainFixture(t, 11712)
	client := &connection.Client{CommanderID: players[0].ID}
	ctx := context.Background()
	const topicID = 71 // 新年红包, the topic containing all the words below
	type step struct {
		name  string
		word  uint32
		value uint32
		gold  uint32
	}
	claim := func(t *testing.T, s step) *protobuf.SC_11713 {
		t.Helper()
		reply, err := game.juusChatReply(client, &protobuf.CS_11712{
			ChatGroupId: proto.Uint32(topicID),
			ChatId:      proto.Uint32(s.word),
			Value:       proto.Uint32(s.value),
		})
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		return reply
	}
	gold := func(t *testing.T) uint32 {
		t.Helper()
		rows, err := game.DB.ListResources(ctx, client.CommanderID)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ResourceID == ResourceGold {
				return row.Amount
			}
		}
		return 0
	}
	if got := claim(t, step{name: "locked topic", word: 2447, value: 1000}); got.GetResult() == 0 || len(got.GetDropList()) != 0 {
		t.Fatalf("locked topic: %v", got)
	}
	if err := game.handleJuusActivateTopics(client, &protobuf.CS_11722{ChatGroupIdList: []uint32{topicID}}); err != nil {
		t.Fatal(err)
	}

	for _, s := range []step{
		{name: "group packet 1000", word: 2447, value: 1000, gold: 648},
		{name: "group packet 1000 again", word: 2447, value: 1000},
		{name: "group packet 1001", word: 2461, value: 1001, gold: 233},
		{name: "single packet 1003", word: 2485, value: 1003, gold: 888},
		{name: "emoji", word: 2444, value: 43},
		{name: "ordinary reply", word: 2449, value: 1},
		{name: "ordinary reply updated", word: 2449, value: 2},
	} {
		t.Run(s.name, func(t *testing.T) {
			before := gold(t)
			reply := claim(t, s)
			var wantDrops [][3]uint32
			if s.gold != 0 {
				wantDrops = [][3]uint32{{dropTypeResource, ResourceGold, s.gold}}
			}
			if got := dropsOf(reply.GetDropList()); reply.GetResult() != 0 || !slices.Equal(got, wantDrops) {
				t.Fatalf("SC_11713 result = %d, drops = %v, want success and %v", reply.GetResult(), got, wantDrops)
			}
			if after := gold(t); after != before+s.gold {
				t.Fatalf("gold after claim = %d, want %d + %d", after, before, s.gold)
			}
		})
	}

	groups, err := game.juusGroups(ctx, client.CommanderID)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups.GetGroups()) != 1 || len(groups.GetGroups()[0].GetChatGroupList()) != 1 {
		t.Fatalf("expected one activated topic, got %v", groups)
	}
	topic := groups.GetGroups()[0].GetChatGroupList()[0]
	wantReplies := [][2]uint32{{2447, 1000}, {2461, 1001}, {2485, 1003}, {2444, 43}, {2449, 2}}
	var gotReplies [][2]uint32
	for _, reply := range topic.GetReplyList() {
		gotReplies = append(gotReplies, [2]uint32{reply.GetKey(), reply.GetValue()})
	}
	if topic.GetId() != topicID || !slices.Equal(gotReplies, wantReplies) {
		t.Fatalf("topic %d replies = %v, want topic %d replies %v", topic.GetId(), gotReplies, topicID, wantReplies)
	}
}
