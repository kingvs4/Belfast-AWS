package game

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	"github.com/ggmolly/belfast/internal/connection"
	"github.com/ggmolly/belfast/internal/db"
	"github.com/ggmolly/belfast/internal/gamedata"
	"github.com/ggmolly/belfast/internal/protobuf"
)

// The client requests both active posts and official accounts on its timer.
// A saved regular post can still be read after its timer has been removed.
type juusPost struct {
	message     *protobuf.INS_MESSAGE
	canActivate bool
}

func (post juusPost) published(now uint32) bool {
	return post.message != nil && post.message.GetTime() <= now
}

var juusPosts map[uint32]juusPost

func loadJuusPosts() error {
	juusPosts = map[uint32]juusPost{}
	text, err := gamedata.ServerFile("juus_posts.txtpb")
	if text == nil || err != nil {
		return err
	}
	var list protobuf.SC_11706
	if err := prototext.Unmarshal(text, &list); err != nil {
		return fmt.Errorf("juus posts: %w", err)
	}
	if len(list.InsMessageList) == 0 {
		return nil
	}
	templates, err := gamedata.Table[struct {
		Active uint32 `json:"is_active"`
		Type   uint32 `json:"type"`
	}]("activity_ins_template")
	if err != nil {
		return err
	}
	const officialAccount = 2
	posts := make(map[uint32]juusPost, len(list.InsMessageList))
	for _, message := range list.InsMessageList {
		id := message.GetId()
		cfg, ok := templates[id]
		if !ok || id == 0 || message.GetTime() == 0 || posts[id].message != nil {
			return fmt.Errorf("juus posts: missing template, invalid time or duplicate post %d", id)
		}
		posts[id] = juusPost{message: message, canActivate: cfg.Active == 1 || cfg.Type == officialAccount}
	}
	juusPosts = posts
	return nil
}

// Delay is relative to the commander's saved comment, including on reload.
type juusReply struct {
	ID    uint32 `json:"id"`
	Delay uint32 `json:"delay"`
	Text  string `json:"text"`
}

// Answers are keyed by post ID and 1-based option. Older files can omit text.
var juusOptionReplies map[uint32]map[uint32][]juusReply

func loadJuusOptionReplies() error {
	juusOptionReplies = nil
	text, err := gamedata.ServerFile("juus_option_replies.json")
	if text == nil || err != nil {
		return err
	}
	if err := json.Unmarshal(text, &juusOptionReplies); err != nil {
		return fmt.Errorf("juus option replies: %w", err)
	}
	return nil
}

// CS_11701 cmd values (ActivityConst.INSTAGRAM_OP_*)
const (
	juusOpUpdate   = 1 // also sent to activate a post once its time came
	juusOpLike     = 3
	juusOpShare    = 4
	juusOpMarkRead = 5
)

// activity_ins_chat_group row: a chat topic and the character it is with
type juusTopicConfig struct {
	ShipGroup uint32 `json:"ship_group"`
}

// activity_ins_chat_language row: a chat line with a type-specific param.
type juusWordConfig struct {
	Type  uint32          `json:"type"`
	Param json.RawMessage `json:"param"`
}

// Activity chat words use type 3 for red packets (param is the packet ID)
// and type 4 for emojis. ChatConst.Channel uses 3 and 4 for public and friends.
const juusWordRedPacket = 3

// activity_ins_redpackage row: content is the drop
type juusRedPacketConfig struct {
	Content []uint32 `json:"content"`
}

var (
	juusTopicConfigs map[uint32]juusTopicConfig
	// juusRedPackets are the drops of the red packet chat lines, by
	// activity_ins_chat_language id
	juusRedPackets map[uint32][]uint32
)

// loadJuusData reads the Juus chats and the posts the server sends.
func loadJuusData() error {
	var words map[uint32]juusWordConfig
	var packets map[uint32]juusRedPacketConfig
	err := gamedata.LoadAll(
		gamedata.Load("activity_ins_chat_group", &juusTopicConfigs),
		gamedata.Load("activity_ins_chat_language", &words),
		gamedata.Load("activity_ins_redpackage", &packets),
		gamedata.Load("activity_ins_ship_group_template", &juusChatConfigs),
		loadJuusPosts,
		loadJuusOptionReplies,
	)
	if err != nil {
		return err
	}
	juusRedPackets = map[uint32][]uint32{}
	for chatID, word := range words {
		if word.Type != juusWordRedPacket {
			continue
		}
		var id uint64
		var text string
		var number float64
		if json.Unmarshal(word.Param, &text) == nil {
			id, _ = strconv.ParseUint(text, 10, 32)
		} else if json.Unmarshal(word.Param, &number) == nil {
			id = uint64(number)
		}
		if packet, ok := packets[uint32(id)]; ok && len(packet.Content) >= 3 {
			juusRedPackets[chatID] = packet.Content
		}
	}
	return nil
}

// juusMessage is a post as the commander sees it: liked, read, and their
// comment with the answers it got.
func juusMessage(row db.CommanderJuusPost) *protobuf.INS_MESSAGE {
	base := juusPosts[row.PostID].message
	if base == nil {
		return nil
	}
	post := proto.Clone(base).(*protobuf.INS_MESSAGE)
	if row.IsGood {
		post.IsGood = proto.Uint32(1)
		post.Good = proto.Uint32(post.GetGood() + 1)
	}
	if row.IsRead {
		post.IsRead = proto.Uint32(1)
	}
	if row.CommentDiscuss != 0 {
		for _, discuss := range post.PlayerDiscuss {
			index := int(row.CommentIndex) - 1
			if discuss.GetId() != row.CommentDiscuss || index < 0 || index >= len(discuss.TextList) {
				continue
			}
			discuss.Text = proto.String(discuss.TextList[index])
			discuss.TextList = nil
			discuss.Time = proto.Uint32(row.CommentTime)
			for _, reply := range juusOptionReplies[row.PostID][row.CommentIndex] {
				discuss.NpcReply = append(discuss.NpcReply, reply.ID)
				post.NpcReply = append(post.NpcReply, &protobuf.INS_NPC{
					Id:   proto.Uint32(reply.ID),
					Time: proto.Uint32(row.CommentTime + reply.Delay),
					Text: proto.String(reply.Text),
				})
			}
		}
	}
	return post
}

func (game *Game) handleJuusPosts(client *connection.Client, req *protobuf.CS_11705) error {
	reply, err := game.juusList(context.Background(), client.CommanderID, req.GetIdList(), uint32(time.Now().Unix()))
	if err != nil {
		return err
	}
	return client.Send(reply)
}

// RequestNew/OldInstagramDataCommand only retrieves already pushed posts.
func (game *Game) juusList(ctx context.Context, commanderID uint32, ids []uint32, now uint32) (*protobuf.SC_11706, error) {
	rows, err := game.DB.ListJuusPosts(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	byID := make(map[uint32]db.CommanderJuusPost, len(rows))
	for _, row := range rows {
		byID[row.PostID] = row
	}
	reply := &protobuf.SC_11706{}
	for _, id := range ids {
		if row, ok := byID[id]; ok && juusPosts[id].published(now) {
			reply.InsMessageList = append(reply.InsMessageList, juusMessage(row))
			delete(byID, id)
		}
	}
	return reply, nil
}

func (game *Game) handleJuusPostOp(client *connection.Client, req *protobuf.CS_11701) error {
	post, err := game.juusPostOp(context.Background(), client.CommanderID, req, uint32(time.Now().Unix()))
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_11702{Result: result(err), Data: post})
}

func (game *Game) juusPostOp(ctx context.Context, commanderID uint32, req *protobuf.CS_11701, now uint32) (*protobuf.INS_MESSAGE, error) {
	id := req.GetId()
	post := juusPosts[id]
	if !post.published(now) {
		return nil, errRefused
	}
	var row db.CommanderJuusPost
	err := game.DB.InTx(ctx, func(q *db.Queries) error {
		var err error
		switch req.GetCmd() {
		case juusOpUpdate, juusOpShare:
			// Cmd 1 doubles as refresh. Only a timer-eligible post can create a row.
			if req.GetCmd() == juusOpUpdate && post.canActivate {
				if err := q.CreateJuusPost(ctx, db.CreateJuusPostParams{CommanderID: commanderID, PostID: id}); err != nil {
					return err
				}
			}
			row, err = q.GetJuusPost(ctx, db.GetJuusPostParams{CommanderID: commanderID, PostID: id})
		case juusOpLike:
			row, err = q.LikeJuusPost(ctx, db.LikeJuusPostParams{CommanderID: commanderID, PostID: id})
		case juusOpMarkRead:
			row, err = q.ReadJuusPost(ctx, db.ReadJuusPostParams{CommanderID: commanderID, PostID: id})
		default:
			return errRefused
		}
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errRefused
	}
	if err != nil {
		return nil, err
	}
	return juusMessage(row), nil
}

func (game *Game) handleJuusComment(client *connection.Client, req *protobuf.CS_11703) error {
	post, err := game.juusComment(context.Background(), client.CommanderID, req, uint32(time.Now().Unix()))
	if err != nil && !refused(err) {
		return err
	}
	return client.Send(&protobuf.SC_11704{Result: result(err), Data: post})
}

func (game *Game) juusComment(ctx context.Context, commanderID uint32, req *protobuf.CS_11703, now uint32) (*protobuf.INS_MESSAGE, error) {
	post := juusPosts[req.GetId()]
	if !post.published(now) || req.GetDiscuss() == 0 || req.GetIndex() == 0 {
		return nil, errRefused
	}
	if !slices.ContainsFunc(post.message.PlayerDiscuss, func(discuss *protobuf.INS_PLAYER) bool {
		return discuss.GetId() == req.GetDiscuss() && req.GetIndex() <= uint32(len(discuss.TextList))
	}) {
		return nil, errRefused
	}
	key := db.GetJuusPostParams{CommanderID: commanderID, PostID: req.GetId()}
	var saved db.CommanderJuusPost
	// Store begins an immediate transaction. Concurrent choices must check the
	// saved option under the same write lock as the update and its readback.
	err := game.DB.InTx(ctx, func(q *db.Queries) error {
		row, err := q.GetJuusPost(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			return errRefused
		}
		if err != nil {
			return err
		}
		if row.CommentDiscuss != 0 {
			return errRefused
		}
		if err := q.CommentJuusPost(ctx, db.CommentJuusPostParams{
			CommentDiscuss: req.GetDiscuss(),
			CommentIndex:   req.GetIndex(),
			CommentTime:    now,
			CommanderID:    commanderID,
			PostID:         req.GetId(),
		}); err != nil {
			return err
		}
		saved, err = q.GetJuusPost(ctx, key)
		if err == nil && (saved.CommentDiscuss != req.GetDiscuss() || saved.CommentIndex != req.GetIndex() || saved.CommentTime != now) {
			return errRefused
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return juusMessage(saved), nil
}

// juusGroups is SC_11711, the Juus chats (InstagramChatProxy): the unlocked
// topics grouped by character, each with the commander's answers, and the
// chat's settings: background skin, care, and the topic shown (the latest
// one unlocked until the commander picks one). CS_11710 replies with it.
func (game *Game) juusGroups(ctx context.Context, commanderID uint32) (*protobuf.SC_11711, error) {
	topics, err := game.DB.ListJuusTopics(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	rows, err := game.DB.ListJuusGroups(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	settings := make(map[uint32]db.CommanderJuusGroup, len(rows))
	for _, row := range rows {
		settings[row.GroupID] = row
	}
	replies, err := game.DB.ListJuusReplies(ctx, commanderID)
	if err != nil {
		return nil, err
	}
	answers := map[uint32][]*protobuf.KEYVALUE_P11{}
	for _, reply := range replies {
		answers[reply.TopicID] = append(answers[reply.TopicID], &protobuf.KEYVALUE_P11{Key: proto.Uint32(reply.ChatID), Value: proto.Uint32(reply.Value)})
	}
	msg := &protobuf.SC_11711{}
	groups := map[uint32]*protobuf.JUUS_GROUP{}
	for _, topic := range topics {
		shipGroup := juusTopicConfigs[topic.TopicID].ShipGroup
		group, ok := groups[shipGroup]
		if !ok {
			group = &protobuf.JUUS_GROUP{Id: proto.Uint32(shipGroup)}
			groups[shipGroup] = group
			msg.Groups = append(msg.Groups, group)
		}
		group.CurChatGroup = proto.Uint32(topic.TopicID)
		readFlag := uint32(0)
		if topic.ReadFlag {
			readFlag = 1
		}
		chat := &protobuf.JUUS_CHAT_GROUP{Id: proto.Uint32(topic.TopicID), OpTime: proto.Uint32(topic.OpTime), ReadFlag: proto.Uint32(readFlag), ReplyList: answers[topic.TopicID]}
		group.ChatGroupList = append(group.ChatGroupList, chat)
	}
	for _, group := range msg.Groups {
		setting := settings[group.GetId()]
		group.SkinId, group.Favorite = proto.Uint32(setting.SkinID), proto.Uint32(setting.Favorite)
		if setting.CurTopic == 0 {
			continue
		}
		for _, chat := range group.ChatGroupList {
			if chat.GetId() == setting.CurTopic {
				group.CurChatGroup = proto.Uint32(setting.CurTopic)
			}
		}
	}
	return msg, nil
}

// activity_ins_ship_group_template row: a chat's character, type 1 a ship
// (its id is the ship group), 2 a group chat
type juusChatConfig struct {
	Type uint32 `json:"type"`
}

const juusChatShip = 1

var juusChatConfigs map[uint32]juusChatConfig

// juusChatGroup tells whether the commander has a chat with group: one of
// its topics unlocked.
func (game *Game) juusChatGroup(ctx context.Context, commanderID, group uint32) (bool, error) {
	topics, err := game.DB.ListJuusTopics(ctx, commanderID)
	if err != nil {
		return false, err
	}
	for _, topic := range topics {
		if juusTopicConfigs[topic.TopicID].ShipGroup == group {
			return true, nil
		}
	}
	return false, nil
}

// juusSkinAllowed is whether a ship's chat can take skinID as background,
// the skins InstagramChat:GetSkins offers unlocked: the ship's own or one
// its group shares (ship_data_group share_group_id), owned, or its default
// skin once the ship is in the archives, its oath skin once oathed, its
// retrofit skin once retrofitted (the lockFrame of the background picker,
// juuschat_background_tip2).
func (game *Game) juusSkinAllowed(ctx context.Context, commanderID, group, skinID uint32) (bool, error) {
	skin, ok := shipSkins[skinID]
	if !ok || (skin.group != group && !slices.Contains(shareGroups[group], skin.group)) {
		return false, nil
	}
	owned, err := ownedSkins(ctx, game.DB.Queries, commanderID, time.Now())
	if err != nil {
		return false, err
	}
	if hasSkin(owned, skinID) {
		return true, nil
	}
	groups, err := game.DB.ListShipGroups(ctx, commanderID)
	if err != nil {
		return false, err
	}
	for _, row := range groups {
		if row.GroupID != skin.group {
			continue
		}
		switch skin.skinType {
		case skinTypeDefault:
			return true, nil
		case skinTypePropose:
			return row.MarryFlag > 0, nil
		case skinTypeRemake:
			return row.Trans, nil
		}
	}
	return false, nil
}

// handleJuusSkin sets a ship chat's background skin (InstagramChatCommand
// SET_SKIN, CS_11714); 0 goes back to the ship's painting.
func (game *Game) handleJuusSkin(client *connection.Client, req *protobuf.CS_11714) error {
	ctx := context.Background()
	group, skinID := req.GetGroupId(), req.GetSkinId()
	ok, err := game.juusChatGroup(ctx, client.CommanderID, group)
	if err == nil && ok {
		ok = juusChatConfigs[group].Type == juusChatShip
	}
	if err == nil && ok && skinID != 0 {
		ok, err = game.juusSkinAllowed(ctx, client.CommanderID, group, skinID)
	}
	if err != nil {
		return err
	}
	if !ok {
		return client.Send(&protobuf.SC_11715{Result: result(errRefused)})
	}
	if err := game.DB.SetJuusGroupSkin(ctx, db.SetJuusGroupSkinParams{CommanderID: client.CommanderID, GroupID: group, SkinID: skinID}); err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11715{Result: result(nil)})
}

// handleJuusCare sets a chat's care flag (InstagramChatCommand SET_CARE,
// CS_11716): 1 cared for, 0 not, as the care button toggles it.
func (game *Game) handleJuusCare(client *connection.Client, req *protobuf.CS_11716) error {
	ctx := context.Background()
	ok, err := game.juusChatGroup(ctx, client.CommanderID, req.GetGroupId())
	if err != nil {
		return err
	}
	if !ok || req.GetValue() > 1 {
		return client.Send(&protobuf.SC_11717{Result: result(errRefused)})
	}
	if err := game.DB.SetJuusGroupFavorite(ctx, db.SetJuusGroupFavoriteParams{CommanderID: client.CommanderID, GroupID: req.GetGroupId(), Favorite: req.GetValue()}); err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11717{Result: result(nil)})
}

// handleJuusTopic sets the topic a chat shows (InstagramChatCommand
// SET_TOPIC, CS_11718): one of its topics the commander unlocked (the topic
// picker only lists the active ones).
func (game *Game) handleJuusTopic(client *connection.Client, req *protobuf.CS_11718) error {
	ctx := context.Background()
	id := req.GetChatGroupId()
	topics, err := game.DB.ListJuusTopics(ctx, client.CommanderID)
	if err != nil {
		return err
	}
	config, ok := juusTopicConfigs[id]
	unlocked := slices.ContainsFunc(topics, func(topic db.ListJuusTopicsRow) bool { return topic.TopicID == id })
	if !ok || !unlocked {
		return client.Send(&protobuf.SC_11719{Result: result(errRefused)})
	}
	if err := game.DB.SetJuusGroupTopic(ctx, db.SetJuusGroupTopicParams{CommanderID: client.CommanderID, GroupID: config.ShipGroup, CurTopic: id}); err != nil {
		return err
	}
	return client.Send(&protobuf.SC_11719{Result: result(nil)})
}

// handleJuusGroups answers InstagramChatCommand with the commander's Juus
// chats (SC_11711).
func (game *Game) handleJuusGroups(client *connection.Client, req *protobuf.CS_11710) error {
	groups, err := game.juusGroups(context.Background(), client.CommanderID)
	if err != nil {
		return err
	}
	return client.Send(groups)
}

// handleJuusActivateTopics unlocks chat topics (InstagramChatCommand
// ACTIVATE_TOPIC): one result per topic, 0 when it exists, and the unlock
// time.
func (game *Game) handleJuusActivateTopics(client *connection.Client, req *protobuf.CS_11722) error {
	ctx := context.Background()
	now := uint32(time.Now().Unix())
	reply := &protobuf.SC_11723{OpTime: proto.Uint32(now)}
	for _, id := range req.GetChatGroupIdList() {
		if _, ok := juusTopicConfigs[id]; !ok {
			reply.ResultList = append(reply.ResultList, *result(errRefused))
			continue
		}
		if _, err := game.DB.ActivateJuusTopic(ctx, db.ActivateJuusTopicParams{CommanderID: client.CommanderID, TopicID: id, OpTime: now}); err != nil {
			return err
		}
		reply.ResultList = append(reply.ResultList, *result(nil))
	}
	return client.Send(reply)
}

// handleJuusChatReply records the commander's answer in a chat topic
// (InstagramChatCommand REPLY: chat_id is the line answered, value the
// option); opening a red packet line gives its activity_ins_redpackage
// content.
func (game *Game) handleJuusChatReply(client *connection.Client, req *protobuf.CS_11712) error {
	reply, err := game.juusChatReply(client, req)
	if err != nil {
		return err
	}
	return client.Send(reply)
}

func (game *Game) juusChatReply(client *connection.Client, req *protobuf.CS_11712) (*protobuf.SC_11713, error) {
	ctx := context.Background()
	now := uint32(time.Now().Unix())
	reply := &protobuf.SC_11713{Result: result(nil), OpTime: proto.Uint32(now)}
	err := game.tx(ctx, client, func(tx *Tx) error {
		touched, err := tx.TouchJuusTopic(ctx, db.TouchJuusTopicParams{OpTime: now, CommanderID: client.CommanderID, TopicID: req.GetChatGroupId()})
		if err != nil {
			return err
		}
		if touched == 0 {
			reply.Result = result(errRefused)
			return nil
		}
		drop, redPacket := juusRedPackets[req.GetChatId()]
		if redPacket {
			// The saved reply marks the packet as opened. Check before the
			// upsert, in the same transaction as recording and granting it.
			replies, err := tx.ListJuusReplies(ctx, client.CommanderID)
			if err != nil {
				return err
			}
			if slices.ContainsFunc(replies, func(saved db.ListJuusRepliesRow) bool {
				return saved.TopicID == req.GetChatGroupId() && saved.ChatID == req.GetChatId()
			}) {
				return nil
			}
		}
		if err := tx.AddJuusReply(ctx, db.AddJuusReplyParams{CommanderID: client.CommanderID, TopicID: req.GetChatGroupId(), ChatID: req.GetChatId(), Value: req.GetValue()}); err != nil {
			return err
		}
		if !redPacket {
			return nil
		}
		reply.DropList = configDrops([][]uint32{drop})
		return tx.grantDrops(reply.DropList)
	})
	if err != nil {
		return nil, err
	}
	return reply, nil
}

// handleJuusTopicsRead marks chat topics read (InstagramChatCommand
// SET_READTIP), all of them when the list is empty.
func (game *Game) handleJuusTopicsRead(client *connection.Client, req *protobuf.CS_11720) error {
	ctx := context.Background()
	if len(req.GetChatGroupIdList()) == 0 {
		if err := game.DB.ReadAllJuusTopics(ctx, client.CommanderID); err != nil {
			return err
		}
	}
	for _, id := range req.GetChatGroupIdList() {
		if err := game.DB.ReadJuusTopic(ctx, db.ReadJuusTopicParams{CommanderID: client.CommanderID, TopicID: id}); err != nil {
			return err
		}
	}
	return client.Send(&protobuf.SC_11721{Result: result(nil)})
}
