package bot

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/automuteus/automuteus/v8/internal/server"
	"github.com/automuteus/automuteus/v8/pkg/settings"
	"github.com/bwmarrin/discordgo"
)

// bumped for public rollout. Don't need to update the status message more than once every 2 secs prob
const DeferredEditSeconds = 2
const colorSelectID = "select-color"

const captureWaitingInstruction = "🔌 AmongUsCaptureの接続待ちです。\nホストURLとコードを入力して接続してください。"

type GameStateMessage struct {
	MessageID        string `json:"messageID"`
	MessageChannelID string `json:"messageChannelID"`
	LeaderID         string `json:"leaderID"`
	CreationTimeUnix int64  `json:"creationTimeUnix"`

	HostTalkMode         bool            `json:"hostTalkMode,omitempty"`
	HostTalkRevision     uint64          `json:"hostTalkRevision,omitempty"`
	HostTalkManagedUsers map[string]bool `json:"hostTalkManagedUsers,omitempty"`
}

func MakeGameStateMessage() GameStateMessage {
	return GameStateMessage{
		MessageID:        "",
		MessageChannelID: "",
		LeaderID:         "",
		CreationTimeUnix: 0,
	}
}

func (gsm *GameStateMessage) Exists() bool {
	return gsm.MessageID != "" && gsm.MessageChannelID != ""
}

func (dgs *GameState) DeleteGameStateMsg(s *discordgo.Session, reset bool) bool {
	retValue := false
	if dgs.GameStateMsg.Exists() {
		err := s.ChannelMessageDelete(dgs.GameStateMsg.MessageChannelID, dgs.GameStateMsg.MessageID)
		if err != nil {
			retValue = false
		} else {
			retValue = true
		}
	}
	// whether or not we were successful in deleting the message, reset the state
	if reset {
		dgs.GameStateMsg = MakeGameStateMessage()
	}
	return retValue
}

var DeferredEdits = make(map[string]*discordgo.MessageEmbed)
var DeferredEditsLock = sync.Mutex{}
var deferredNameLinkComponents = make(map[string][]discordgo.MessageComponent)

// ==== 色情報マスタ ====
//
//	key: 英語の色名キーワード（label や value に含まれる文字）
type colorInfo struct {
	JPName string // カタカナ名
	Square string // 色イメージ用の四角絵文字
}

var colorInfoMap = []struct {
	Key  string
	Info colorInfo
}{
	{"red", colorInfo{JPName: "レッド", Square: "🟥"}},
	{"black", colorInfo{JPName: "ブラック", Square: "⬛"}},
	{"white", colorInfo{JPName: "ホワイト", Square: "⬜"}},
	{"rose", colorInfo{JPName: "ローズ", Square: "🌸"}},

	{"blue", colorInfo{JPName: "ブルー", Square: "🔵"}},
	{"cyan", colorInfo{JPName: "シアン", Square: "🟦"}},
	{"yellow", colorInfo{JPName: "イエロー", Square: "🟨"}},
	{"pink", colorInfo{JPName: "ピンク", Square: "💗"}},

	{"purple", colorInfo{JPName: "パープル", Square: "🟣"}},
	{"orange", colorInfo{JPName: "オレンジ", Square: "🟧"}},
	{"banana", colorInfo{JPName: "バナナ", Square: "🍌"}},
	{"coral", colorInfo{JPName: "コーラル", Square: "🧱"}},

	{"lime", colorInfo{JPName: "ライム", Square: "🥬"}},
	{"green", colorInfo{JPName: "グリーン", Square: "🌲"}},
	{"gray", colorInfo{JPName: "グレー", Square: "⬜"}},
	{"maroon", colorInfo{JPName: "マルーン", Square: "🍷"}},

	{"brown", colorInfo{JPName: "ブラウン", Square: "🤎"}},
	{"tan", colorInfo{JPName: "タン", Square: "🟫"}},
}

// 色ボタン用のラベルと「クルー絵文字を使うかどうか」を決定
func buildColorButtonMeta(opt discordgo.SelectMenuOption) (label string, useCrewEmoji bool) {
	// ✖ はずす（X）用
	if opt.Value == X || strings.EqualFold(opt.Label, X) ||
		strings.EqualFold(opt.Value, UnlinkEmojiName) || strings.EqualFold(opt.Label, UnlinkEmojiName) {
		return "リンク解除", false
	}

	// label と value をまとめて小文字に
	lower := strings.ToLower(opt.Label + " " + opt.Value)

	// 色名キーワードにマッチしたら、その情報を使う
	for _, entry := range colorInfoMap {
		if strings.Contains(lower, entry.Key) {
			// ラベルは 「レッド 🟥」のようにカタカナ＋色イメージ
			return fmt.Sprintf("%s %s", entry.Info.JPName, entry.Info.Square), true
		}
	}

	// どれにもマッチしなかった場合は元ラベルのまま & クルー絵文字は使う
	return opt.Label, true
}

// Note this is not a pointer; we never expect the underlying DGS to change on an edit
func (dgs GameState) dispatchEdit(s *discordgo.Session, me *discordgo.MessageEmbed) (newEdit bool) {
	if !ValidFields(me) {
		return false
	}

	DeferredEditsLock.Lock()

	// if it isn't found, then start the worker to wait to start it (this is a UNIQUE edit)
	if _, ok := DeferredEdits[dgs.GameStateMsg.MessageID]; !ok {
		go deferredEditWorker(s, dgs.GameStateMsg.MessageChannelID, dgs.GameStateMsg.MessageID)
		newEdit = true
	}
	// whether or not it's found, replace the contents with the new message
	DeferredEdits[dgs.GameStateMsg.MessageID] = me
	deferredNameLinkComponents[dgs.GameStateMsg.MessageID] = dgs.selfNameLinkComponents()
	DeferredEditsLock.Unlock()
	return newEdit
}

func (dgs GameState) shouldRefresh() bool {
	// discord dictates that we can't edit messages that are older than 1 hour
	return (time.Now().Sub(time.Unix(dgs.GameStateMsg.CreationTimeUnix, 0))) > time.Hour
}

func ValidFields(me *discordgo.MessageEmbed) bool {
	for _, v := range me.Fields {
		if v == nil {
			return false
		}
		if v.Name == "" || v.Value == "" {
			return false
		}
	}
	return true
}

func RemovePendingDGSEdit(messageID string) {
	DeferredEditsLock.Lock()
	delete(DeferredEdits, messageID)
	delete(deferredNameLinkComponents, messageID)
	DeferredEditsLock.Unlock()
}

func deferredEditWorker(s *discordgo.Session, channelID, messageID string) {
	time.Sleep(time.Second * time.Duration(DeferredEditSeconds))

	DeferredEditsLock.Lock()
	me := DeferredEdits[messageID]
	components, hasComponents := deferredNameLinkComponents[messageID]
	delete(DeferredEdits, messageID)
	delete(deferredNameLinkComponents, messageID)
	DeferredEditsLock.Unlock()

	if me != nil {
		if hasComponents {
			editMessageEmbed(s, channelID, messageID, me, components)
		} else {
			editMessageEmbed(s, channelID, messageID, me)
		}
	}
}

// ===== プレイヤー名選択付きの CreateMessage =====

func (dgs *GameState) CreateMessage(s *discordgo.Session, me *discordgo.MessageEmbed, channelID string, authorID string) bool {

	// ======================================================
	// ★追加: Capture未接続なら「ボタン無し」で送信
	// ======================================================
	if !dgs.CaptureConnected {
		if me != nil {
			if me.Description != "" {
				me.Description += "\n\n"
			}
			me.Description += captureWaitingInstruction
		}

		msg := sendEmbedWithComponents(s, channelID, me, []discordgo.MessageComponent{})
		if msg != nil {
			dgs.GameStateMsg.LeaderID = authorID
			dgs.GameStateMsg.MessageChannelID = msg.ChannelID
			dgs.GameStateMsg.MessageID = msg.ID
			dgs.GameStateMsg.CreationTimeUnix = time.Now().Unix()
			return true
		}
		return false
	}

	components := dgs.selfNameLinkComponents()

	msg := sendEmbedWithComponents(s, channelID, me, components)
	if msg != nil {
		dgs.GameStateMsg.LeaderID = authorID
		dgs.GameStateMsg.MessageChannelID = msg.ChannelID
		dgs.GameStateMsg.MessageID = msg.ID
		dgs.GameStateMsg.CreationTimeUnix = time.Now().Unix()
		return true
	}
	return false
}

// ===== ここまで CreateMessage =====

func (bot *Bot) DispatchRefreshOrEdit(readOnlyDgs *GameState, dgsRequest GameStateRequest, sett *settings.GuildSettings) {
	if readOnlyDgs.shouldRefresh() {
		bot.RefreshGameStateMessage(dgsRequest, sett)
	} else {
		edited := readOnlyDgs.dispatchEdit(bot.PrimarySession, bot.gameStateResponse(readOnlyDgs, sett))
		if edited {
			server.RecordDiscordRequests(bot.RedisInterface.client, server.MessageEdit, 1)
		}
	}
}
