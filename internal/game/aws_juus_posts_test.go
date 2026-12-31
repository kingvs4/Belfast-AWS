package game

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/protobuf"
)

func TestCNJuusPostCatalog(t *testing.T) {
	loadCNJuusForTest(t)
	if len(juusPosts) != 31 || len(juusOptionReplies) != 31 {
		t.Fatalf("posts=%d reply tables=%d", len(juusPosts), len(juusOptionReplies))
	}
	seen := map[uint32]bool{}
	checkNPC := func(n *protobuf.INS_NPC) {
		t.Helper()
		if n.GetId() == 0 || seen[n.GetId()] || n.GetTime() == 0 || strings.TrimSpace(n.GetText()) == "" {
			t.Fatalf("invalid or duplicate NPC %d", n.GetId())
		}
		seen[n.GetId()] = true
	}
	var discussions, replies, answers, missingPictures int
	for id, post := range juusPosts {
		base := post.message
		if base.GetId() != id || base.GetText() == "" || len(base.PlayerDiscuss) != 1 || len(base.PlayerDiscuss[0].TextList) != 2 {
			t.Fatalf("missing content or choices on %d", id)
		}
		if post.canActivate != (id >= 684) || post.published(base.GetTime()-1) || !post.published(base.GetTime()) {
			t.Fatalf("incorrect timer on %d", id)
		}
		if base.GetPicture() == "" {
			missingPictures++
			if !(id >= 684 && id <= 689 || id >= 20018 && id <= 20020) {
				t.Fatalf("unexpected missing picture on %d", id)
			}
		}
		var linked []uint32
		for _, d := range base.NpcDiscuss {
			checkNPC(d)
			linked = append(linked, d.NpcReply...)
			discussions++
		}
		if len(linked) != len(base.NpcReply) {
			t.Fatalf("detached reply on %d", id)
		}
		for i, n := range base.NpcReply {
			checkNPC(n)
			if n.GetId() != linked[i] {
				t.Fatalf("%d reply %d has no matching parent", id, n.GetId())
			}
			replies++
		}
		for _, index := range []uint32{1, 2} {
			row := db.CommanderJuusPost{PostID: id, CommentDiscuss: id, CommentIndex: index, CommentTime: base.GetTime() + 10}
			msg := juusMessage(row)
			choice := msg.PlayerDiscuss[0]
			want := juusOptionReplies[id][index]
			if len(want) == 0 || len(choice.NpcReply) != len(want) || len(msg.NpcReply) != len(base.NpcReply)+len(want) ||
				choice.GetText() == "" || choice.GetText() != base.PlayerDiscuss[0].TextList[index-1] || len(choice.TextList) != 0 {
				t.Fatalf("invalid reply set on %d option %d", id, index)
			}
			for i, answer := range want {
				n := msg.NpcReply[len(base.NpcReply)+i]
				checkNPC(n)
				if choice.NpcReply[i] != answer.ID || n.GetId() != answer.ID || n.GetTime() != row.CommentTime+answer.Delay || n.GetText() != answer.Text {
					t.Fatalf("%d option %d lost reply %d", id, index, answer.ID)
				}
				answers++
			}
			_, err := proto.Marshal(msg)
			must(t, err)
		}
	}
	if discussions != 213 || replies != 375 || answers != 184 || missingPictures != 9 {
		t.Fatalf("discussions=%d replies=%d answers=%d missing pictures=%d", discussions, replies, answers, missingPictures)
	}
	newYear := juusPosts[20020].message
	if newYear.GetTime() != 1798095600 || !strings.HasPrefix(newYear.GetText(), "大家有没有发现") ||
		len(newYear.NpcDiscuss) != 11 || !slices.Equal(newYear.NpcDiscuss[10].NpcReply, []uint32{100687, 100688, 100689}) ||
		!slices.Equal(newYear.PlayerDiscuss[0].TextList, []string{"很期待能和大家一起跨年", "……看起来这会是个不眠夜"}) ||
		len(juusOptionReplies[20020][1]) != 4 || juusOptionReplies[20020][1][0].ID != 100691 ||
		len(juusOptionReplies[20020][2]) != 3 || juusOptionReplies[20020][2][0].ID != 100696 {
		t.Fatal("incorrect New Year post time, discussion tree or option order")
	}
	duncan := juusPosts[689].message
	if duncan.GetTime() != 1798099200 || !strings.HasPrefix(duncan.GetText(), "呼叫零号特工") ||
		len(duncan.NpcDiscuss) != 3 || !slices.Equal(duncan.NpcDiscuss[1].NpcReply, []uint32{7764, 7765, 7766}) ||
		!slices.Equal(duncan.PlayerDiscuss[0].TextList, []string{"B计划是什么？", "零号特工准备就绪！请发送任务坐标"}) ||
		len(juusOptionReplies[689][1]) != 1 || juusOptionReplies[689][1][0].ID != 7772 ||
		len(juusOptionReplies[689][2]) != 1 || juusOptionReplies[689][2][0].ID != 7774 {
		t.Fatal("incorrect Duncan post time, discussion tree or option order")
	}
	poll := juusPosts[20013].message
	parent := poll.NpcDiscuss[3]
	if parent.GetId() != 100407 || !slices.Equal(parent.NpcReply, []uint32{100408, 100409}) ||
		!slices.ContainsFunc(poll.NpcReply, func(r *protobuf.INS_NPC) bool {
			return r.GetId() == 100409 && r.GetTime() == 1788503100 && r.GetText() == "问卷的答复字数可以多给一些吗？现在不够写"
		}) {
		t.Fatal("missing CN survey answer or parent link")
	}
	if juusPosts[20018].message.GetTime() != 1795500000 || juusPosts[20007].message.NpcDiscuss[0].GetTime() != 1781162460 ||
		juusPosts[20001].message.NpcDiscuss[0].GetTime() != 1797350400 {
		t.Fatal("wrong CN publication or persisted discussion times")
	}
}

func juusOpRequest(id, cmd uint32) *protobuf.CS_11701 {
	return &protobuf.CS_11701{Id: proto.Uint32(id), Cmd: proto.Uint32(cmd)}
}

func juusChoice(id, discuss, index uint32) *protobuf.CS_11703 {
	return &protobuf.CS_11703{Id: proto.Uint32(id), Discuss: proto.Uint32(discuss), Index: proto.Uint32(index)}
}

func TestCNJuusActivationAndReload(t *testing.T) {
	loadCNJuusForTest(t)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "juus.db")
	store, err := db.Open(path)
	must(t, err)
	g := &Game{DB: store}
	t.Cleanup(func() { must(t, g.DB.Close()) })
	player, err := store.CreateCommander(ctx, db.CreateCommanderParams{AccountID: 1, Name: "Juus", StarterShip: 101171, RegisteredAt: 1})
	must(t, err)
	cid := player.ID
	const now = 1797391800 // 684, exactly at publication
	op := func(id, cmd, at uint32) *protobuf.INS_MESSAGE {
		t.Helper()
		msg, err := g.juusPostOp(ctx, cid, juusOpRequest(id, cmd), at)
		must(t, err)
		return msg
	}
	for _, req := range []*protobuf.CS_11701{
		juusOpRequest(684, 1), juusOpRequest(674, 1), juusOpRequest(689, 1), juusOpRequest(20020, 1), juusOpRequest(20018, 4),
		juusOpRequest(20018, 3), juusOpRequest(20018, 5), juusOpRequest(20018, 2),
	} {
		if post, err := g.juusPostOp(ctx, cid, req, now-1); !refused(err) || post != nil {
			t.Fatalf("unexpected operation before activation %v: %v", req, err)
		}
	}
	ids := []uint32{20018, 674, 684, 684, 99999, 20001}
	list, err := g.juusList(ctx, cid, ids, now)
	must(t, err)
	if len(list.InsMessageList) != 0 {
		t.Fatal("read created posts")
	}
	must(t, store.CreateJuusPost(ctx, db.CreateJuusPostParams{CommanderID: cid, PostID: 674}))
	for _, id := range []uint32{674, 684, 20001, 20018} {
		if op(id, 1, now).GetId() != id {
			t.Fatalf("refresh/activate %d", id)
		}
	}
	for range 2 {
		if msg := op(684, 3, now); msg.GetGood() != 1 || msg.GetIsGood() != 1 {
			t.Fatal("repeating like changed count")
		}
	}
	op(684, 5, now)
	op(684, 4, now)
	op(684, 1, now)
	if post, err := g.juusPostOp(ctx, cid, juusOpRequest(684, 3), now-1); post != nil || !refused(err) {
		t.Fatal("saved future post was accessible")
	}
	if post, err := g.juusComment(ctx, cid, juusChoice(684, 684, 1), now-1); post != nil || !refused(err) {
		t.Fatal("comment accepted before publication")
	}
	list, err = g.juusList(ctx, cid, []uint32{684}, now-1)
	must(t, err)
	if len(list.InsMessageList) != 0 {
		t.Fatal("future post leaked into list")
	}
	op(20015, 1, now)
	const newYearAt, duncanAt = 1798095600, 1798099200
	for _, post := range []struct{ id, at uint32 }{{20020, newYearAt}, {689, duncanAt}} {
		if msg, err := g.juusPostOp(ctx, cid, juusOpRequest(post.id, 1), post.at-1); !refused(err) || msg != nil {
			t.Fatalf("post %d available before publication: %v", post.id, err)
		}
		if msg := op(post.id, 1, post.at); msg.GetId() != post.id {
			t.Fatalf("post %d unavailable at publication", post.id)
		}
	}
	newYearChoice, err := g.juusComment(ctx, cid, juusChoice(20020, 20020, 1), newYearAt)
	must(t, err)
	duncanChoice, err := g.juusComment(ctx, cid, juusChoice(689, 689, 2), duncanAt)
	must(t, err)
	chosen, err := g.juusComment(ctx, cid, juusChoice(20015, 20015, 2), now)
	must(t, err)
	first := chosen.NpcReply[len(juusPosts[20015].message.NpcReply)]
	if first.GetTime() != now+56 || first.GetText() != "是把想说的话……慢慢说给重要的人听？" || first.GetId() != 100509 {
		t.Fatal("timed reply lost its saved selection or text")
	}
	must(t, store.Close())
	reopened, err := db.Open(path)
	must(t, err)
	g.DB = reopened
	if !proto.Equal(chosen, op(20015, 1, now+500)) {
		t.Fatal("refresh after reopening changed a saved comment or reply times")
	}
	if !proto.Equal(newYearChoice, op(20020, 1, newYearAt+500)) || !proto.Equal(duncanChoice, op(689, 1, duncanAt+500)) {
		t.Fatal("refresh changed a saved New Year or Duncan reply")
	}
	list, err = g.juusList(ctx, cid, ids, now+500)
	must(t, err)
	if len(list.InsMessageList) != 4 {
		t.Fatalf("got %d saved posts", len(list.InsMessageList))
	}
	for i, id := range []uint32{20018, 674, 684, 20001} {
		if list.InsMessageList[i].GetId() != id {
			t.Fatalf("wrong request order at %d", i)
		}
	}
	if post := list.InsMessageList[2]; post.GetIsRead() != 1 || post.GetGood() != 1 || post.GetIsGood() != 1 {
		t.Fatal("saved read and like lost")
	}
	client := &connection.Client{CommanderID: cid}
	must(t, g.handleJuusPostOp(client, juusOpRequest(20018, 1)))
	must(t, g.handleJuusComment(client, juusChoice(20018, 20018, 1)))
	must(t, g.handleJuusPosts(client, &protobuf.CS_11705{IdList: ids}))
	row, err := reopened.GetJuusPost(ctx, db.GetJuusPostParams{CommanderID: cid, PostID: 20018})
	must(t, err)
	if row.CommentIndex != 1 {
		t.Fatal("11703 failed to persist choice")
	}
}

func TestCNJuusChoiceTransaction(t *testing.T) {
	loadCNJuusForTest(t)
	g, players := plainFixture(t, 11703, 11803)
	ctx := t.Context()
	cid, other := players[0].ID, players[1].ID
	const id, now = 20018, 1795501000
	_, err := g.juusPostOp(ctx, cid, juusOpRequest(id, 1), now)
	must(t, err)
	for _, req := range []*protobuf.CS_11703{
		juusChoice(99999, id, 1), juusChoice(id, 20017, 1), juusChoice(id, id, 0), juusChoice(id, id, 3), juusChoice(id, 0, 1),
	} {
		if msg, err := g.juusComment(ctx, cid, req, now); !refused(err) || msg != nil {
			t.Fatalf("accepted %v: %v", req, err)
		}
	}
	choose := func(owner, index uint32) (*protobuf.INS_MESSAGE, error) {
		return g.juusComment(ctx, owner, juusChoice(id, id, index), now)
	}
	if msg, err := choose(other, 1); !refused(err) || msg != nil {
		t.Fatal("choice without activation")
	}
	manualSQL(t, g, "CREATE TRIGGER hide_juus AFTER UPDATE OF comment_index ON commander_juus_posts BEGIN DELETE FROM commander_juus_posts WHERE commander_id=NEW.commander_id AND post_id=NEW.post_id; END")
	msg, err := choose(cid, 2)
	manualSQL(t, g, "DROP TRIGGER hide_juus")
	if !errors.Is(err, sql.ErrNoRows) || msg != nil {
		t.Fatalf("lost readback should roll back: %v", err)
	}
	key := db.GetJuusPostParams{CommanderID: cid, PostID: id}
	row, err := g.DB.GetJuusPost(ctx, key)
	must(t, err)
	if row.CommentDiscuss != 0 || row.CommentTime != 0 || row.CommentIndex != 0 {
		t.Fatal("partial choice persisted")
	}
	type outcome struct {
		index uint32
		post  *protobuf.INS_MESSAGE
		err   error
	}
	start := make(chan struct{})
	results := make(chan outcome, 2)
	for _, index := range []uint32{1, 2} {
		go func() {
			<-start
			post, err := choose(cid, index)
			results <- outcome{index, post, err}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	must(t, winner.err)
	if !refused(loser.err) || loser.post != nil {
		t.Fatalf("two choices committed: %v", loser.err)
	}
	if msg, err := choose(cid, winner.index); !refused(err) || msg != nil {
		t.Fatal("duplicate choice accepted")
	}
	row, err = g.DB.GetJuusPost(ctx, key)
	must(t, err)
	if row.CommentIndex != winner.index || !proto.Equal(juusMessage(row), winner.post) {
		t.Fatal("winner overwritten")
	}
	clean, err := g.juusPostOp(ctx, other, juusOpRequest(id, 1), now)
	must(t, err)
	if len(clean.PlayerDiscuss[0].TextList) != 2 || clean.PlayerDiscuss[0].GetText() != "" || len(clean.NpcReply) != 19 {
		t.Fatal("comment leaked to another commander")
	}
}
