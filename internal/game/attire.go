package game

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// const.lua DROP_TYPE_*: the frames AttireProxy keeps (model/vo/attire),
// the port wallpapers (LivingAreaCoverProxy) and the combat UIs
const (
	dropTypeIconFrame = 14 // item_data_frame
	dropTypeChatFrame = 15 // item_data_chat
	dropTypeCover     = 29 // DROP_TYPE_LIVINGAREA_COVER, livingarea_cover
	dropTypeCombatUI  = 31 // DROP_TYPE_COMBAT_UI_STYLE, item_data_battleui
)

// AttireConst.TYPE_*: what CS_11005 applies
const (
	attireTypeIconFrame = 2
	attireTypeChatFrame = 3
	attireTypeCombatUI  = 4
)

// defaultAppearance is the frame, wallpaper and combat UI everyone has (id
// 0 of item_data_frame, item_data_chat, livingarea_cover, item_data_battleui).
const defaultAppearance = 0

// combatUIConfig is an item_data_battleui row: is_unlock 0 is owned by
// everyone (CombatUIStyle.isOwned).
type combatUIConfig struct {
	IsUnlock uint32 `json:"is_unlock"`
}

type frameConfig struct {
	TimeLimitType uint32 `json:"time_limit_type"`
	TimeSecond    uint32 `json:"time_second"`
}

var (
	iconFrames map[uint32]frameConfig    // item_data_frame
	chatFrames map[uint32]frameConfig    // item_data_chat
	combatUIs  map[uint32]combatUIConfig // item_data_battleui
	covers     map[uint32]frameConfig    // livingarea_cover
)

func attireTable(kind uint32) map[uint32]frameConfig {
	switch kind {
	case dropTypeIconFrame:
		return iconFrames
	case dropTypeChatFrame:
		return chatFrames
	case dropTypeCover:
		return covers
	}
	return nil
}

func frameLifetime(kind, id uint32) uint32 {
	if kind != dropTypeIconFrame && kind != dropTypeChatFrame {
		return 0
	}
	config := attireTable(kind)[id]
	if config.TimeLimitType == 1 {
		return config.TimeSecond
	}
	return 0
}

func loadAttireData() error {
	return gamedata.LoadAll(
		gamedata.Load("item_data_frame", &iconFrames),
		gamedata.Load("item_data_chat", &chatFrames),
		gamedata.Load("item_data_battleui", &combatUIs),
		gamedata.Load("livingarea_cover", &covers),
	)
}

// ownedAttire is what SC_11003 lists of the commander's cosmetics:
// icon_frame_list and chat_frame_list (AttireProxy: time is a timed frame's
// end, AttireFrame.updateData), battle_ui_list (only unlocked combat UIs)
// and cover.covers (the wallpapers unlocked, LivingAreaCoverProxy).
type ownedAttire struct {
	icons, chats      []*protobuf.IDTIMEINFO
	combatUIs, covers []uint32
}

func activeAttireFrames(ctx context.Context, queries *db.Queries, commanderID uint32) ([]db.ListActiveAttireFramesRow, error) {
	return queries.ListActiveAttireFrames(ctx, db.ListActiveAttireFramesParams{CommanderID: commanderID, Now: time.Now().Unix()})
}

func attireFrames(ctx context.Context, queries *db.Queries, commanderID uint32) (ownedAttire, error) {
	var owned ownedAttire
	frames, err := activeAttireFrames(ctx, queries, commanderID)
	if err != nil {
		return owned, err
	}
	for _, frame := range frames {
		end := frame.ExpiresAt
		if end == 0 && frameLifetime(frame.DropType, frame.FrameID) > 0 {
			// A legacy permanent grant has no expiry. AttireFrame.isExpired
			// considers zero already expired for a timed template.
			end = math.MaxUint32
		}
		switch frame.DropType {
		case dropTypeIconFrame:
			owned.icons = append(owned.icons, &protobuf.IDTIMEINFO{Id: proto.Uint32(frame.FrameID), Time: proto.Uint32(end)})
		case dropTypeChatFrame:
			owned.chats = append(owned.chats, &protobuf.IDTIMEINFO{Id: proto.Uint32(frame.FrameID), Time: proto.Uint32(end)})
		case dropTypeCombatUI:
			owned.combatUIs = append(owned.combatUIs, frame.FrameID)
		case dropTypeCover:
			owned.covers = append(owned.covers, frame.FrameID)
		}
	}
	return owned, nil
}

// AttireProxy adds one period per drop entry. An active frame renews
// from its end. An expired one starts over without restoring its old slot.
func (tx *Tx) addAttireFrame(kind, id uint32) error {
	grant := db.AddAttireFrameParams{CommanderID: tx.commanderID, DropType: kind, FrameID: id}
	life := frameLifetime(kind, id)
	if life == 0 {
		return tx.AddAttireFrame(tx.ctx, grant)
	}
	now := time.Now().Unix()
	end, err := tx.GetAttireFrameEnd(tx.ctx, db.GetAttireFrameEndParams(grant))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err := tx.AddAttireFrame(tx.ctx, grant); err != nil {
			return err
		}
	case err != nil:
		return err
	case end == 0:
		return nil // Permanent ownership predates timed grants.
	case int64(end) <= now:
		look, err := storedAppearance(tx.ctx, tx.Queries, tx.commanderID)
		if err != nil {
			return err
		}
		if kind == dropTypeIconFrame && look.IconFrame == id || kind == dropTypeChatFrame && look.ChatFrame == id {
			if err := tx.wearAttire(kind, defaultAppearance); err != nil {
				return err
			}
		}
	}
	next := max(now, int64(end)) + int64(life)
	if next > math.MaxUint32 {
		return errRefused
	}
	return tx.SetAttireFrameEnd(tx.ctx, db.SetAttireFrameEndParams{
		CommanderID: tx.commanderID, DropType: kind, FrameID: id, ExpiresAt: uint32(next),
	})
}

// Read the stored selection when revoking a frame, including one that expired.
func storedAppearance(ctx context.Context, queries *db.Queries, commanderID uint32) (db.CommanderAppearance, error) {
	row, err := queries.GetAppearance(ctx, commanderID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.CommanderAppearance{CommanderID: commanderID}, nil
	}
	return row, err
}

// Login, other players and the back-office all see the effective selection.
func appearance(ctx context.Context, queries *db.Queries, commanderID uint32) (db.CommanderAppearance, error) {
	row, err := storedAppearance(ctx, queries, commanderID)
	if err != nil {
		return row, err
	}
	for _, slot := range []struct {
		kind uint32
		id   *uint32
	}{{dropTypeIconFrame, &row.IconFrame}, {dropTypeChatFrame, &row.ChatFrame}} {
		if frameLifetime(slot.kind, *slot.id) == 0 {
			continue
		}
		owned, err := ownsAttire(ctx, queries, commanderID, slot.kind, *slot.id)
		if err != nil {
			return row, err
		}
		if !owned {
			*slot.id = defaultAppearance
		}
	}
	return row, nil
}

// ownsAttire tells whether the commander may use the cosmetic id of drop
// type kind: the default (0) always, a combat UI everyone has
// (is_unlock 0), else one it got (attire_frames).
func ownsAttire(ctx context.Context, queries *db.Queries, commanderID, kind, id uint32) (bool, error) {
	if id == defaultAppearance {
		return true, nil
	}
	if kind == dropTypeCombatUI && combatUIs[id].IsUnlock == 0 {
		return true, nil
	}
	end, err := queries.GetAttireFrameEnd(ctx, db.GetAttireFrameEndParams{CommanderID: commanderID, DropType: kind, FrameID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return end == 0 || int64(end) > time.Now().Unix(), nil
}

// wearAttire sets the selected cosmetic after the caller checks ownership.
func (tx *Tx) wearAttire(kind, id uint32) error {
	switch kind {
	case dropTypeCombatUI:
		return tx.SetBattleUI(tx.ctx, db.SetBattleUIParams{CommanderID: tx.commanderID, BattleUi: id})
	case dropTypeIconFrame:
		return tx.SetIconFrame(tx.ctx, db.SetIconFrameParams{CommanderID: tx.commanderID, IconFrame: id})
	case dropTypeChatFrame:
		return tx.SetChatFrame(tx.ctx, db.SetChatFrameParams{CommanderID: tx.commanderID, ChatFrame: id})
	}
	return tx.SetCover(tx.ctx, db.SetCoverParams{CommanderID: tx.commanderID, Cover: id})
}

// handleAttireApply answers AttireApplyCommand (Attire screen, Apply): the
// icon frame, chat frame or combat UI the commander now uses. It comes back
// in SC_11003 (display.icon_frame / chat_frame, battle_ui) and in every
// DISPLAYINFO other players see. The client only sends ids AttireProxy
// knows; one the commander doesn't own is refused (the client only prints
// the result). Never captured: built from the Lua alone.
func (game *Game) handleAttireApply(client *connection.Client, req *protobuf.CS_11005) error {
	ctx := context.Background()
	id := req.GetId()
	var kind uint32
	var known bool
	switch req.GetType() {
	case attireTypeIconFrame:
		kind = dropTypeIconFrame
		_, known = iconFrames[id]
	case attireTypeChatFrame:
		kind = dropTypeChatFrame
		_, known = chatFrames[id]
	case attireTypeCombatUI:
		kind = dropTypeCombatUI
		_, known = combatUIs[id]
	}
	if !known {
		return client.Send(&protobuf.SC_11006{Result: result(errRefused)})
	}
	err := game.DB.InTx(ctx, func(q *db.Queries) error {
		owned, err := ownsAttire(ctx, q, client.CommanderID, kind, id)
		if err != nil {
			return err
		}
		if !owned {
			return errRefused
		}
		return newTx(ctx, q, client.CommanderID).wearAttire(kind, id)
	})
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_11006{Result: result(err)})
}
