package game

import (
	"time"

	"github.com/ggmolly/belfast/internal/protobuf"
)

// Regular exchange goods use the displayed prices and monthly world state.
// Collection-task goods have separate task semantics and remain refused.
func (tx *Tx) buyWorldManualGoods(id, count uint32, goods shopGoods, now time.Time) ([]*protobuf.DROPINFO, error) {
	state, err := tx.worldState(now)
	if err != nil {
		return nil, err
	}
	if !state.activated() || state.Count.Progress < worldSystemDailyTask {
		return nil, errRefused
	}
	var bought uint32
	index := -1
	for i, row := range state.OutShopBuys {
		if row.ID == id {
			bought = row.Count
			index = i
		}
	}
	if goods.times > 0 && uint64(bought)+uint64(count) > uint64(goods.times) {
		return nil, errRefused
	}
	price, ok := goods.price(count, 100, now)
	amount, known := goods.amount(count, 1)
	if !ok || !known {
		return nil, errRefused
	}
	if err := tx.SpendShopResource(goods.ResourceType, price); err != nil {
		return nil, err
	}
	drops := []*protobuf.DROPINFO{dropInfo(goods.Type, goods.target, amount)}
	if err := tx.grantWorldDrops(state, drops); err != nil {
		return nil, err
	}
	if index < 0 {
		state.OutShopBuys = append(state.OutShopBuys, worldCount{ID: id, Count: count})
	} else {
		state.OutShopBuys[index].Count += count
	}
	tx.event(TaskEvent{SubType: 314, Count: 1})
	return drops, tx.saveWorldState(state)
}
