package game

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// 夜班修复窗口 A3 (2026-12-06): limited construction pools of ACTIVITY_TYPE_
// BUILDSHIP_1 (1). Static client-side evidence only (patches/03-*/未验证项.md).
//
// CS_11202 cmd 1 (BuildShipPoolsPage -> ActivityOperationCommand) builds arg1
// ships in the pool of the activity's config_id (ship_data_create_material),
// arg2 0 paying gold and items. The ships are builds like the permanent
// pools' (the same dock, quick finish and collect), the activity's data1 counts
// the builds. cmd 2 (BuildPoolExchangeCommand) trades data1 for a ship:
// ship_data_create_exchange[activity id]: every exchange_request builds one
// exchange_ship_id, up to exchange_available_times, data2 counts them.
const activityTypeBuildShip = 1

// ActivityConst.ACTIVITY_TYPE_NEWSERVER_BUILD: the new server's construction,
// handled by the same client command as type 1 (ActivityOperationCommand) and
// with the same exchange (BuildShipProxy); its pool has no rate-up ship.
const activityTypeNewServerBuild = 85

// ActivityConst.ACTIVITY_TYPE_BUILD_FREE: its data1 is how many build tickets
// (the virtual item of config_client[1]) the commander holds, and a build of
// the pool of config_data[1] can be paid with them (cmd 1, arg2 1).
const activityTypeBuildFree = 80

// activityBuildPools are the type 1 activities this implements: the pool of
// each is its config_id. A type 1 activity not listed here is refused as it
// was before (the other 73 are historical pools with no evidence of their draw).
var activityBuildPools = map[uint32]bool{
	1000147: true, // 复刻包 9 限定建造，池 16
	51401:   true, // 真理学院：限定建造，池 4（702131/705101 工期取 wiki「真理学院的转校生」页 01:32:00 / 06:00:00，补丁 75）

	// 复刻包 2–8 的限定建造（数据齐：池行、UP 舰模板与建造时间、兑换行；
	// 夜班 09 项，C 阶段对 type 1 其余 73 行逐行探测后，能用同一框架抽的 7 个）
	1000007: true, // 池 15
	1000027: true, // 池 16，兑换 307151
	1000047: true, // 池 16，兑换 407041
	1000067: true, // 池 17，兑换 605081
	1000087: true, // 池 17，兑换 205161
	1000107: true, // 池 15
	1000127: true, // 池 16，兑换 307161

	// 新服庆典建造（type 85，池 11 "庆典新手建造"，无 UP 舰：全部是自拟的常驻池补位，见 notes/自拟数值登记.md；40 次兑换企业 107061）
	8044: true, 8056: true, 8083: true, 8094: true, 8105: true, 8119: true, 8134: true,
}

// activityBuildUpScale is the denominator of the weights in the activity's
// config_data [[ship template, weight]]: weight / 10000 is the chance of a
// build being that ship (1000147: 200 -> 2%, 50 -> 0.5%, 250 -> 2.5%, which
// are the percentages the pool page shows). A weight that is more than its
// rarity's share (the 10000 of the one ultra rare, whose share is 1.2%) means
// the whole share.
const activityBuildUpScale = 10000.0

type activityBuildExchange struct {
	Request uint32   `json:"exchange_request"`
	Times   uint32   `json:"exchange_available_times"`
	Ships   []uint32 `json:"exchange_ship_id"`
}

var (
	activityBuildMaterials map[uint32]buildPool
	activityBuildExchanges map[uint32]activityBuildExchange
	// activityBuildRoll is a uniform draw in [0,1) and activityBuildChoose one
	// of n (tests replace them).
	activityBuildRoll   = func() float64 { return rand.Float64() }
	activityBuildChoose = func(n int) int { return rand.IntN(n) }
)

// activityBuildUps are the rate-up ships of the historical limited constructions
// whose activity_template config_data was emptied (activity_build_up.json, made
// by scripts/p21_build_up.py from the exchange row's ship and the client's
// buildship_tip names; the weights are 自拟, see notes/自拟数值登记.md). An id here
// is served even with no ship listed: its draw then holds the permanent pools'
// ships only.
var activityBuildUps map[uint32][][]uint32

// loadActivityBuildUps reads the table, which is optional.
func loadActivityBuildUps() error {
	_, err := gamedata.Feature(gamedata.Load("activity_build_up", &activityBuildUps))
	return err
}

// activityBuildEnabled tells whether the type 1 / 85 activity id is served: the
// whitelist, or a historical pool of activity_build_up.
func activityBuildEnabled(id uint32) bool {
	_, derived := activityBuildUps[id]
	return activityBuildPools[id] || derived
}

func loadActivityBuildData() error {
	return gamedata.LoadAll(
		gamedata.Load("ship_data_create_material", &activityBuildMaterials),
		gamedata.Load("ship_data_create_exchange", &activityBuildExchanges),
	)
}

// activityBuildUp is a rate-up ship of an activity pool: its template, its
// rarity and its chance inside the rarity's share (0..1).
type activityBuildUp struct {
	template uint32
	rarity   uint32
	share    float64
}

// activityBuildDraw is everything a build of an activity needs.
type activityBuildDraw struct {
	pool   buildPool
	rates  []rarityRate // rarity shares from the pool's rate_tip, rarest first
	total  float64
	ups    map[uint32][]activityBuildUp
	others map[uint32][]uint32 // non-UP ships of the permanent pools by rarity
}

var activityRateTipLine = regexp.MustCompile(`^(?:<color=#([0-9A-Fa-f]{6})>[^<]*</color>|[^<]*?)\s*[:：]\s*([0-9.]+)%`)

// activityBuildSetup reads the activity's pool, rarity shares and rate-up ships
// and checks they can be drawn: nil when anything is missing or inconsistent
// (a pool the client shows but the server can't give is refused, not guessed).
func activityBuildSetup(config activityConfig) *activityBuildDraw {
	pool, ok := activityBuildMaterials[config.ConfigID]
	if !ok || pool.Gold == 0 && pool.Item == 0 {
		return nil
	}
	// the first rate of each rarity, as loadShipData reads the permanent pools'
	tip := map[uint32]float64{}
	for _, line := range pool.RateTip {
		match := activityRateTipLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		rate, err := strconv.ParseFloat(match[2], 64)
		rarity, named := uint32(shipRarityGray), true
		if match[1] != "" {
			rarity, named = rarityByRateColor[strings.ToLower(match[1])]
		}
		if _, seen := tip[rarity]; err != nil || !named || seen {
			continue
		}
		tip[rarity] = rate
	}
	draw := &activityBuildDraw{pool: pool, ups: map[uint32][]activityBuildUp{}, others: map[uint32][]uint32{}}
	for rarity, rate := range tip {
		if rate > 0 {
			draw.rates = append(draw.rates, rarityRate{rarity, rate})
			draw.total += rate
		}
	}
	slices.SortFunc(draw.rates, func(a, b rarityRate) int { return cmp.Compare(b.rarity, a.rarity) })
	if len(draw.rates) == 0 || draw.total <= 0 {
		return nil
	}
	var weights [][]uint32
	if derived, ok := activityBuildUps[config.ID]; ok {
		// a historical pool: the ships of the table that this server can build
		for _, entry := range derived {
			if len(entry) != 2 || entry[1] == 0 {
				continue
			}
			ship, known := shipTemplates[entry[0]]
			if _, owned := ownableShip(entry[0]); !known || !owned || buildTimes[entry[0]] == 0 || tipShare(draw, ship.Rarity) <= 0 {
				continue
			}
			weights = append(weights, entry)
		}
	} else if err := json.Unmarshal(config.ConfigData, &weights); err != nil || (len(weights) == 0 && config.Type != activityTypeNewServerBuild) {
		return nil
	}
	upShip := map[uint32]bool{}
	for _, entry := range weights {
		if len(entry) != 2 || entry[1] == 0 {
			return nil
		}
		template := entry[0]
		ship, ok := shipTemplates[template]
		if _, owned := ownableShip(template); !ok || !owned || buildTimes[template] == 0 {
			return nil
		}
		share := tipShare(draw, ship.Rarity)
		if share <= 0 {
			return nil
		}
		chance := min(float64(entry[1])/activityBuildUpScale, share)
		draw.ups[ship.Rarity] = append(draw.ups[ship.Rarity], activityBuildUp{template, ship.Rarity, chance / share})
		upShip[template] = true
	}
	for _, ups := range draw.ups {
		sum := 0.0
		for _, up := range ups {
			sum += up.share
		}
		if sum > 1+1e-9 {
			return nil
		}
	}
	// the ships that fill a rarity's share beside the rate-up ones: those of
	// the permanent pools (自拟，见 notes/自拟数值登记.md)
	for _, id := range slices.Sorted(maps.Keys(buildPools)) {
		for rarity, ships := range buildPools[id].candidates {
			for _, template := range ships {
				if !upShip[template] && !slices.Contains(draw.others[rarity], template) {
					draw.others[rarity] = append(draw.others[rarity], template)
				}
			}
		}
	}
	for rarity := range draw.others {
		slices.Sort(draw.others[rarity])
	}
	// a share the rate-up ships don't fill and nothing else can: the draw can't be made
	for _, r := range draw.rates {
		sum := 0.0
		for _, up := range draw.ups[r.rarity] {
			sum += up.share
		}
		if sum < 1-1e-9 && len(draw.others[r.rarity]) == 0 {
			return nil
		}
	}
	return draw
}

// tipShare is the share (0..1) of a rarity in the pool's rate_tip, 0 when it has none.
func tipShare(draw *activityBuildDraw, rarity uint32) float64 {
	for _, r := range draw.rates {
		if r.rarity == rarity {
			return r.rate / draw.total
		}
	}
	return 0
}

// roll is one build: a rarity by the shares, then a rate-up ship by its chance
// inside the share, else one of the other ships of the rarity.
func (draw *activityBuildDraw) roll() (template, duration uint32) {
	pick := activityBuildRoll() * draw.total
	rarity := draw.rates[len(draw.rates)-1].rarity // if rounding leaves the roll positive
	for _, r := range draw.rates {
		if pick -= r.rate; pick < 0 {
			rarity = r.rarity
			break
		}
	}
	within := activityBuildRoll()
	for _, up := range draw.ups[rarity] {
		if within -= up.share; within < 0 {
			return up.template, buildTimes[up.template]
		}
	}
	others := draw.others[rarity]
	template = others[activityBuildChoose(len(others))]
	return template, buildTimes[template]
}

// buildActivityShips is cmd 1: count builds in the activity's pool, paid in gold
// and items, queued behind the commander's other builds; data1 counts them.
func (tx *Tx) buildActivityShips(config activityConfig, count, payment uint32, now time.Time) ([]db.Build, error) {
	if running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, config.ID, now); err != nil || !running {
		if err != nil {
			return nil, err
		}
		return nil, errRefused
	}
	draw := activityBuildSetup(config)
	if draw == nil || count < 1 || count > maxBuilds {
		return nil, errRefused
	}
	builds, err := tx.ListBuilds(tx.ctx, tx.commanderID)
	if err != nil {
		return nil, err
	}
	if len(builds)+int(count) > maxBuilds {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	if uint64(state.Data1)+uint64(count) > uint64(^uint32(0)) {
		return nil, errRefused
	}
	switch payment {
	case 0:
		if err := tx.SpendResource(ResourceGold, draw.pool.Gold*count); err != nil {
			return nil, err
		}
		if err := tx.SpendItem(draw.pool.Item, draw.pool.ItemCount*count); err != nil {
			return nil, err
		}
	case 1:
		// a ticket pays a whole build: no gold, no items (all or nothing, no mix)
		ticket, err := activityBuildTicket(tx.ctx, tx.Queries, tx.commanderID, config.ConfigID, now)
		if err != nil {
			return nil, err
		}
		if err := tx.SpendVirtualCounter(ticket, count); err != nil {
			return nil, err
		}
	default:
		return nil, errRefused
	}
	var started []db.Build
	for range count {
		template, duration := draw.roll()
		start := buildStart(builds, now.Unix())
		build, err := tx.CreateBuild(tx.ctx, db.CreateBuildParams{
			CommanderID: tx.commanderID,
			PoolID:      config.ConfigID,
			TemplateID:  template,
			Duration:    duration,
			FinishTime:  start + int64(duration),
		})
		if err != nil {
			return nil, err
		}
		builds = append(builds, build)
		started = append(started, build)
	}
	state.Data1 += count
	if err := tx.SaveActivity(tx.ctx, db.SaveActivityParams(state)); err != nil {
		return nil, err
	}
	tx.event(TaskEvent{SubType: TaskSubBuild, Count: count})
	return started, tx.addBuildPoints(int64(draw.pool.ExchangeCount) * int64(count))
}

// exchangeActivityBuild is cmd 2: the ship of the activity's exchange once
// data1 reached exchange_request for the next one, up to exchange_available_times.
func (tx *Tx) exchangeActivityBuild(config activityConfig, now time.Time) ([]*protobuf.DROPINFO, error) {
	if running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, config.ID, now); err != nil || !running {
		if err != nil {
			return nil, err
		}
		return nil, errRefused
	}
	exchange, ok := activityBuildExchanges[config.ID]
	if !ok || exchange.Request == 0 || len(exchange.Ships) != 1 {
		return nil, errRefused
	}
	if _, owned := ownableShip(exchange.Ships[0]); !owned {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, config)
	if err != nil {
		return nil, err
	}
	if state.Data2 >= exchange.Times || uint64(state.Data1) < uint64(exchange.Request)*uint64(state.Data2+1) {
		return nil, errRefused
	}
	awards := []*protobuf.DROPINFO{dropInfo(dropTypeShip, exchange.Ships[0], 1)}
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	state.Data2++
	return awards, tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// activityBuildOperation answers CS_11202 of a limited construction activity.
func (game *Game) activityBuildOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	ctx := context.Background()
	now := time.Now()
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	switch req.GetCmd() {
	case 1:
		{
			var started []db.Build
			err = game.tx(ctx, client, func(tx *Tx) (err error) {
				started, err = tx.buildActivityShips(config, req.GetArg1(), req.GetArg2(), now)
				return err
			})
			if err == nil {
				for _, build := range started {
					reply.Build = append(reply.Build, buildInfo(build))
				}
			}
		}
	case 2:
		err = game.tx(ctx, client, func(tx *Tx) (err error) {
			reply.AwardList, err = tx.exchangeActivityBuild(config, now)
			return err
		})
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// activityBuildTicket is the build ticket item of the pool: config_client[1] of
// the one type 80 activity of the pool (config_data) the commander is running.
// Refused when there is none or more than one (which ticket pays would be a guess).
func activityBuildTicket(ctx context.Context, queries *db.Queries, commanderID, pool uint32, now time.Time) (uint32, error) {
	var tickets []uint32
	for _, config := range activitySnapshot().configs {
		if config.Type != activityTypeBuildFree || !slices.Contains(gamedata.IDs(config.ConfigData), pool) {
			continue
		}
		running, err := activityRunning(ctx, queries, commanderID, config.ID, now)
		if err != nil {
			return 0, err
		}
		if running {
			tickets = append(tickets, gamedata.IDs(config.ConfigClient)...)
		}
	}
	if len(tickets) != 1 || tickets[0] == 0 {
		return 0, errRefused
	}
	return tickets[0], nil
}

// buildTicketBalance is the data1 of a type 80 activity: the tickets held.
func buildTicketBalance(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (uint32, bool, error) {
	items := gamedata.IDs(config.ConfigClient)
	if config.Type != activityTypeBuildFree || len(items) != 1 {
		return 0, false, nil
	}
	amount, err := queries.GetVirtualItem(ctx, db.GetVirtualItemParams{CommanderID: commanderID, ItemID: items[0]})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	return amount, true, nil
}
// ActivityConst.ACTIVITY_TYPE_GRAFTING (UrShipRefetchWindow, MainUrShipReFetchSequence,
// GraftingActivityOpCommand): the days after a limited construction ended, in
// which the commander can still take the ship its draws earned. The activity's
// config_id is the construction activity it hands out for. The client takes
// the draws (data1) and the exchanges done (data2) from that activity, asks
// CS_11202 cmd 2 and only while the construction has ended.
const activityTypeGrafting = 10

// graftingLink is the construction activity a grafting activity hands out for and
// its exchange row (ship_data_create_exchange of that activity).
func graftingLink(config activityConfig) (activityConfig, activityBuildExchange, bool) {
	if config.Type != activityTypeGrafting {
		return activityConfig{}, activityBuildExchange{}, false
	}
	link, ok := activitySnapshot().configs[config.ConfigID]
	exchange, has := activityBuildExchanges[config.ConfigID]
	if !ok || link.Type != activityTypeBuildShip || !has || exchange.Request == 0 || exchange.Times == 0 || len(exchange.Ships) != 1 {
		return activityConfig{}, activityBuildExchange{}, false
	}
	return link, exchange, true
}

// graftingProjection is what a grafting activity shows (data1, data2): its
// construction activity's draws and exchanges, the construction row being the
// only place they are kept.
func graftingProjection(ctx context.Context, queries *db.Queries, commanderID uint32, config activityConfig) (data1, data2 uint32, ok bool, err error) {
	link, _, linked := graftingLink(config)
	if !linked {
		return 0, 0, false, nil
	}
	state, err := activityState(ctx, queries, commanderID, link)
	if err != nil {
		return 0, 0, false, err
	}
	return state.Data1, state.Data2, true, nil
}

// graftShip is cmd 2 of a grafting activity: the ship of the construction's
// next exchange, once the construction is over (the client refuses before) and
// data1 reached what that exchange asks, data2 + 1 on the construction's row.
func (tx *Tx) graftShip(config activityConfig, now time.Time) ([]*protobuf.DROPINFO, error) {
	if running, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, config.ID, now); err != nil || !running {
		if err != nil {
			return nil, err
		}
		return nil, errRefused
	}
	link, exchange, ok := graftingLink(config)
	if !ok {
		return nil, errRefused
	}
	if linkRunning, err := activityRunning(tx.ctx, tx.Queries, tx.commanderID, link.ID, now); err != nil || linkRunning {
		if err != nil {
			return nil, err
		}
		return nil, errRefused
	}
	if _, owned := ownableShip(exchange.Ships[0]); !owned {
		return nil, errRefused
	}
	state, err := activityState(tx.ctx, tx.Queries, tx.commanderID, link)
	if err != nil {
		return nil, err
	}
	if state.Data2 >= exchange.Times || uint64(state.Data1) < uint64(exchange.Request)*uint64(state.Data2+1) {
		return nil, errRefused
	}
	awards := []*protobuf.DROPINFO{dropInfo(dropTypeShip, exchange.Ships[0], 1)}
	if err := tx.grantDrops(awards); err != nil {
		return nil, err
	}
	state.Data2++
	return awards, tx.SaveActivity(tx.ctx, db.SaveActivityParams(state))
}

// graftingOperation answers CS_11202 of a grafting activity.
func (game *Game) graftingOperation(client *connection.Client, config activityConfig, req *protobuf.CS_11202) error {
	reply := &protobuf.SC_11203{Result: result(nil)}
	err := errRefused
	if req.GetCmd() == 2 {
		now := time.Now()
		err = game.tx(context.Background(), client, func(tx *Tx) (err error) {
			reply.AwardList, err = tx.graftShip(config, now)
			return err
		})
	}
	if refused(err) {
		return client.Send(&protobuf.SC_11203{Result: result(errRefused)})
	}
	if err != nil {
		return err
	}
	return client.Send(reply)
}