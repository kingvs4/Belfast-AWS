package game

import (
	"context"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 补丁 59 (2026-12-09): the four "常驻复刻" War Archives rows that replaced
// the stages of ten historical events. These tests cover the replacement rows.

func TestPastEventArchivesAreServedWhole(t *testing.T) {
	fullManualFixture(t)
	var rows map[uint32]struct {
		Name       string   `json:"name"`
		ConfigData []uint32 `json:"config_data"`
	}
	if err := gamedata.Load("re_map_template", &rows)(); err != nil {
		t.Fatal(err)
	}
	// re_map_template 30 镜位螺旋, 34 碧海光粼, 36 逆转彩虹之塔, 38 虚像构筑之塔
	want := map[uint32]int{30: 12, 34: 12, 36: 14, 38: 4}
	checked := 0
	for id, n := range want {
		row, ok := rows[id]
		if !ok || len(row.ConfigData) != n {
			t.Errorf("re_map_template %d: %q lists %d chapters, want %d", id, row.Name, len(row.ConfigData), n)
			continue
		}
		for _, chapter := range row.ConfigData {
			template := chapterTemplates[chapter]
			if template == nil {
				t.Errorf("%s: chapter %d is not served", row.Name, chapter)
				continue
			}
			checked++
			if !isRemasterChapter(chapter) {
				t.Errorf("%s: chapter %d is not an archive stage", row.Name, chapter)
			}
			if len(template.grids) == 0 || len(template.bosses) == 0 {
				t.Errorf("%s: chapter %d has %d cells, %d bosses", row.Name, chapter, len(template.grids), len(template.bosses))
			}
			for _, boss := range template.bosses {
				if _, ok := expeditionTemplates[boss]; !ok {
					t.Errorf("%s: chapter %d boss %d is not in expedition_data_template", row.Name, chapter, boss)
				}
			}
			for _, e := range template.enemies {
				if _, ok := expeditionTemplates[e.id]; !ok {
					t.Errorf("%s: chapter %d enemy %d is not in expedition_data_template", row.Name, chapter, e.id)
				}
			}
		}
	}
	if checked != 42 {
		t.Fatalf("%d archive chapters checked, want 42", checked)
	}
}

// a sortie into an archive stage takes 5 tickets, and is refused without
func TestPastEventArchiveSortieTakesTickets(t *testing.T) {
	g, p, _, _, fleet := submarineFixture(t)
	ctx := context.Background()
	client := &connection.Client{CommanderID: p.ID}
	const chapter = uint32(2100341)
	if !isRemasterChapter(chapter) {
		t.Fatalf("%d is not an archive stage", chapter)
	}
	_ = g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet})
	if s, _ := loadChapter(ctx, g.DB.Queries, p.ID); s != nil {
		t.Fatal("a sortie into an archive stage ran without tickets")
	}
	if err := g.DB.Queries.SaveRemasterState(ctx, db.SaveRemasterStateParams{CommanderID: p.ID, Tickets: 7}); err != nil {
		t.Fatal(err)
	}
	if err := g.handleTracking13101(client, &protobuf.CS_13101{Id: proto.Uint32(chapter), Fleet: fleet}); err != nil {
		t.Fatal(err)
	}
	s, err := loadChapter(ctx, g.DB.Queries, p.ID)
	if err != nil || s == nil {
		t.Fatalf("no session after the sortie: %v", err)
	}
	state, err := remasterState(ctx, g.DB.Queries, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if state.Tickets != 2 {
		t.Fatalf("tickets after one sortie: %d, want 2 (7 - %d)", state.Tickets, remasterTicketCost)
	}
}
