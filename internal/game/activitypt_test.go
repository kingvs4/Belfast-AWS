package game

import (
	"context"
	"testing"

	"github.com/ggmolly/belfast/internal/db"
)

func TestPTMark2ActivitiesShowTheirItemAsData4(t *testing.T) {
	game, player := awardFixture(t)
	if err := loadActivityPTData(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// the Core UR exchange page reads activity 1000157's data4, the item
	// activity_event_pt gives that activity as its pt (221018), not 221017
	if ptMark2Items[1000157] != 221018 || ptMark2Items[1000141] != 221017 || ptMark2Items[8142] != 66132 {
		t.Fatalf("links: 1000157=%d 1000141=%d 8142=%d", ptMark2Items[1000157], ptMark2Items[1000141], ptMark2Items[8142])
	}
	give := func(item, amount uint32) {
		if err := game.DB.AddVirtualItem(ctx, db.AddVirtualItemParams{CommanderID: player.ID, ItemID: item, Amount: amount}); err != nil {
			t.Fatal(err)
		}
	}
	give(221017, 6000)
	exchange := activityConfigs[1000157]
	if exchange.Type != activityTypePTBuffMark2 {
		t.Fatalf("1000157 is type %d", exchange.Type)
	}
	// 6000 of the other PT must not show on the exchange page
	if amount, ok := game.activityPTData4(ctx, player.ID, exchange); ok && amount != 0 {
		t.Fatalf("exchange page shows %d from 221017", amount)
	}
	give(221018, 500)
	if amount, ok := game.activityPTData4(ctx, player.ID, exchange); !ok || amount != 500 {
		t.Fatalf("exchange page: %d %v", amount, ok)
	}
	if amount, ok := game.activityPTData4(ctx, player.ID, activityConfigs[1000141]); !ok || amount != 6000 {
		t.Fatalf("1000141: %d %v", amount, ok)
	}
	// an activity that isn't a PT_BUFF_MARK2 gets nothing
	if _, ok := game.activityPTData4(ctx, player.ID, activityConfigs[4]); ok {
		t.Fatal("a level award activity got a data4")
	}
}
