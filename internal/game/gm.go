package game

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// handleGMCommand answers SendCmdCommand, the GM console: world chat messages
// "$ <cmd> [args]" (NotificationMediator), and a few commands the client sends
// itself ("kick" when an NPC collection event ends, "world reset" + "kick"
// from WorldProxy.NetResetWorld). The client only prints msg; it reads
// "CMD:into" and "Result:ok" in it (luaex.lua's battle test), so replies are
// "CMD:<cmd> Result:<outcome> <detail>".
//
// Besides the clock, the console is the local test server's cheat entry:
//
//	$help                                  what follows
//	$time / $nowtime                       server clock
//	$level <n>                             commander level (1 .. max)
//	$gold|$oil|$exploit <n>                resources (player_resource 1, 2, 3)
//	$gem|$freegem|$dorm <n>                resources (4, 14, 6)
//	$guildcoin|$gamecoin|$ticket <n>        resources (8, 11, 12)
//	$res <id> <n>                          any player_resource id
//	$item <id> [n]                         bag item (item_data_statistics)
//	$equip <id> [n]                        equipment (equip_data_statistics)
//	$ship <id> [n]                         ship, with its default gear
//	$skin <id>                             ship skin, for good
//	$spweapon <id> [n]                     augment module (spweapon_data_statistics)
//	$cat <id> [n]                          meowfficer
//	$vitem <id> <n>                        virtual item
//	$give <type> <id> <n>                  any DROP_TYPE_*, 1..52, 9000
//	$max                                   max level and a resource bundle
//
//belfast:static
func (game *Game) handleGMCommand(client *connection.Client, req *protobuf.CS_11100) error {
	cmd, args := gmArgs(req)
	detail, err := game.gmRun(client, cmd, args)
	if err != nil {
		return client.Send(&protobuf.SC_11101{
			Result: result(errRefused),
			Msg:    proto.String(fmt.Sprintf("CMD:%s Result:fail %s", cmd, err)),
		})
	}
	return client.Send(&protobuf.SC_11101{
		Result: result(nil),
		Msg:    proto.String(fmt.Sprintf("CMD:%s Result:ok %s", cmd, detail)),
	})
}

// gmArgs splits the command and its arguments: the client sends cmd and arg1
// to arg4 in their own fields, typed as one "$ cmd arg ..." line.
func gmArgs(req *protobuf.CS_11100) (string, []string) {
	line := strings.Join([]string{req.GetCmd(), req.GetArg1(), req.GetArg2(), req.GetArg3(), req.GetArg4()}, " ")
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", nil
	}
	return strings.ToLower(fields[0]), fields[1:]
}

// gmResources are the resource shortcuts, by player_resource id.
var gmResources = map[string]uint32{
	"gold": 1, "oil": 2, "exploit": 3, "gem": 4, "freegem": 14,
	"dorm": 6, "guildcoin": 8, "gamecoin": 11, "ticket": 12,
}

// gmDrops are the drop shortcuts, by DROP_TYPE_*.
var gmDrops = map[string]uint32{
	"item": dropTypeItem, "equip": dropTypeEquip, "ship": dropTypeShip,
	"skin": dropTypeSkin, "vitem": dropTypeVItem, "spweapon": dropTypeSpWeapon,
	"cat": dropTypeMeowfficer, "furniture": dropTypeFurniture,
}

// gmRun executes one console command and returns what the reply reports.
func (game *Game) gmRun(client *connection.Client, cmd string, args []string) (string, error) {
	switch cmd {
	case "help", "?":
		return "level res gold oil exploit gem freegem dorm guildcoin gamecoin ticket item equip ship skin vitem spweapon cat give max time", nil
	case "kick":
		// what the client sends when an NPC collection event ends (activitynpc.go)
		n, err := game.expireLentShips(context.Background(), client.CommanderID, time.Now())
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%d lent ships returned", n), nil
	case "time", "nowtime":
		now := time.Now()
		return fmt.Sprintf("%d %s", now.Unix(), now.In(gamedata.Zone()).Format(time.DateTime)), nil
	case "level":
		level, err := gmUint(args, 0, 0)
		if err != nil {
			return "", fmt.Errorf("level <n>")
		}
		if err := game.gmSetLevel(client, level); err != nil {
			return "", err
		}
		return fmt.Sprintf("%d (relogin to see the new level)", level), nil
	case "res":
		resource, err := gmUint(args, 0, 0)
		if err != nil {
			return "", fmt.Errorf("res <id> <n>")
		}
		count, err := gmUint(args, 1, 1)
		if err != nil {
			return "", fmt.Errorf("res <id> <n>")
		}
		return game.gmGrantResource(client, resource, count)
	case "give":
		kind, err := gmUint(args, 0, 0)
		if err != nil {
			return "", fmt.Errorf("give <type> <id> <n>")
		}
		id, err := gmUint(args, 1, 0)
		if err != nil {
			return "", fmt.Errorf("give <type> <id> <n>")
		}
		count, err := gmUint(args, 2, 1)
		if err != nil {
			return "", fmt.Errorf("give <type> <id> <n>")
		}
		return game.gmGrant(client, dropInfo(kind, id, count))
	case "max":
		if err := game.gmSetLevel(client, commanderMaxLevel); err != nil {
			return "", err
		}
		if _, err := game.gmGrant(client,
			dropInfo(dropTypeResource, 1, 999999), dropInfo(dropTypeResource, 2, 999999),
			dropInfo(dropTypeResource, 3, 999999), dropInfo(dropTypeResource, 4, 999999),
			dropInfo(dropTypeResource, 6, 999999),
		); err != nil {
			return "", err
		}
		return fmt.Sprintf("level %d, resources 999999 (relogin)", commanderMaxLevel), nil
	}
	if resource, ok := gmResources[cmd]; ok {
		count, err := gmUint(args, 0, 1)
		if err != nil {
			return "", fmt.Errorf("%s <n>", cmd)
		}
		return game.gmGrantResource(client, resource, count)
	}
	if kind, ok := gmDrops[cmd]; ok {
		id, err := gmUint(args, 0, 0)
		if err != nil {
			return "", fmt.Errorf("%s <id> [n]", cmd)
		}
		count, err := gmUint(args, 1, 1)
		if err != nil {
			return "", fmt.Errorf("%s <id> [n]", cmd)
		}
		return game.gmGrant(client, dropInfo(kind, id, count))
	}
	return "", fmt.Errorf("unknown command (try $help)")
}

// gmUint parses argument i, def when it is absent.
func gmUint(args []string, i int, def uint32) (uint32, error) {
	if i >= len(args) || args[i] == "" {
		if def != 0 {
			return def, nil
		}
		return 0, fmt.Errorf("missing argument %d", i+1)
	}
	value, err := strconv.ParseUint(args[i], 10, 32)
	if err != nil || value == 0 && def == 0 {
		return 0, fmt.Errorf("argument %d is not a positive number: %s", i+1, args[i])
	}
	return uint32(value), nil
}

// gmGrantResource adds count of a player_resource to the commander.
func (game *Game) gmGrantResource(client *connection.Client, resource, count uint32) (string, error) {
	if _, err := game.gmGrant(client, dropInfo(dropTypeResource, resource, count)); err != nil {
		return "", err
	}
	return fmt.Sprintf("resource %d +%d", resource, count), nil
}

// gmGrant stores drops the way a reward would, as the request path does (the
// back-office's AdminWrite kicks the commander, which a console shouldn't).
func (game *Game) gmGrant(client *connection.Client, drops ...*protobuf.DROPINFO) (string, error) {
	err := game.tx(context.Background(), client, func(tx *Tx) error {
		if err := tx.grantDrops(drops); err != nil {
			return err
		}
		return tx.recordTechPoints()
	})
	if err != nil {
		return "", err
	}
	var parts []string
	for _, drop := range drops {
		parts = append(parts, fmt.Sprintf("%d:%d:%d", drop.GetType(), drop.GetId(), drop.GetNumber()))
	}
	return "granted " + strings.Join(parts, " ") + " (relogin if the screen doesn't refresh)", nil
}

// gmSetLevel puts the commander at level, as the back-office does but without
// kicking it: the level up counts for the level tasks and opens the research
// academy.
func (game *Game) gmSetLevel(client *connection.Client, level uint32) error {
	if level < 1 || level > commanderMaxLevel {
		return fmt.Errorf("level is 1 to %d", commanderMaxLevel)
	}
	ctx := context.Background()
	return game.tx(ctx, client, func(tx *Tx) error {
		commander, err := tx.GetCommander(ctx, client.CommanderID)
		if err != nil {
			return err
		}
		if err := tx.SetCommanderExp(ctx, db.SetCommanderExpParams{Level: level, Exp: 0, ID: client.CommanderID}); err != nil {
			return err
		}
		if level <= commander.Level {
			return nil
		}
		tx.event(TaskEvent{SubType: TaskSubLevel, Count: level})
		return tx.researchUnlocked(commander.Level, level)
	})
}
