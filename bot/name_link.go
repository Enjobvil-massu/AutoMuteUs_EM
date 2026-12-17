package bot

import (
	"crypto/sha256"
	"fmt"
	"log"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/automuteus/automuteus/v8/bot/command"
	"github.com/automuteus/automuteus/v8/pkg/amongus"
	"github.com/automuteus/automuteus/v8/pkg/game"
	"github.com/automuteus/automuteus/v8/pkg/settings"
	"github.com/bwmarrin/discordgo"
)

const (
	selfNameSelectID = "select-player-name"
	selfNameUnlinkID = "unlink-player-name"
	hostNameSelectID = "link-player-name"
	hostNameUnlinkID = "unlink-host-player"
)

func isNameLinkControl(id string) bool {
	return id == selfNameSelectID || id == selfNameUnlinkID ||
		strings.HasPrefix(id, hostNameSelectID+":") || strings.HasPrefix(id, hostNameUnlinkID+":")
}

func (dgs *GameState) nameLinkReady() bool {
	return dgs != nil && dgs.CaptureConnected && dgs.GameData.GetPhase() == game.LOBBY
}

// Match the existing legacy voice lookup's normalization, not a color.
func legacyNameKey(name string) string {
	return strings.ReplaceAll(strings.ToLower(name), " ", "")
}

func validLegacyName(name string) bool {
	return strings.TrimSpace(name) != "" && legacyNameKey(name) != legacyNameKey(amongus.UnlinkedPlayerName) &&
		utf8.ValidString(name) && utf8.RuneCountInString(name) <= 100 &&
		strings.IndexFunc(name, unicode.IsControl) == -1
}

// The legacy capture path has no stable join-generation ID. Bind an opaque
// selection to the current session, room and exact name; never interpret it
// as a color, array index, or raw Discord custom ID.
func (dgs *GameState) nameLinkToken(name string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(dgs.ConnectCode+"\x00"+dgs.GameData.Room+"\x00"+name)))
}

func (dgs *GameState) nameLinkOptions(targetID string) []discordgo.SelectMenuOption {
	if !dgs.nameLinkReady() {
		return nil
	}
	counts := make(map[string]int)
	for _, player := range dgs.GameData.PlayerData {
		counts[legacyNameKey(player.Name)]++
	}
	claimed := make(map[string]bool)
	for userID, user := range dgs.UserData {
		if userID != targetID {
			claimed[legacyNameKey(user.InGameName)] = true
		}
	}
	options := make([]discordgo.SelectMenuOption, 0)
	for key, player := range dgs.GameData.PlayerData {
		name := player.Name
		normalized := legacyNameKey(name)
		if key != name || !validLegacyName(name) || counts[normalized] != 1 || claimed[normalized] {
			continue
		}
		options = append(options, discordgo.SelectMenuOption{Label: name, Value: dgs.nameLinkToken(name)})
	}
	sort.Slice(options, func(i, j int) bool {
		return options[i].Label < options[j].Label
	})
	// Discord string-select menus accept at most 25 options. Fail closed
	// rather than silently hiding some players if a future lobby is larger.
	if len(options) > 25 {
		return nil
	}
	return options
}

func nameLinkRows(selectID, unlinkID string, options []discordgo.SelectMenuOption, ready bool) []discordgo.MessageComponent {
	disabled := !ready || len(options) == 0
	placeholder := "Among Usの名前を選択してください"
	if !ready {
		placeholder = "ロビーでリンクできます"
	} else if len(options) == 0 {
		placeholder = "選択できるプレイヤーがいません"
	}
	if disabled {
		options = []discordgo.SelectMenuOption{{Label: placeholder, Value: "unavailable"}}
	}
	// discordgo v0.27.1 serializes even a zero-value ComponentEmoji.
	// Discord rejects emoji.name="" with COMPONENT_INVALID_EMOJI (50035).
	for i := range options {
		options[i].Emoji = discordgo.ComponentEmoji{Name: "👤"}
	}
	min := 1
	menu := discordgo.SelectMenu{CustomID: selectID, Placeholder: placeholder, Options: options, MinValues: &min, MaxValues: 1, Disabled: disabled}
	unlink := discordgo.Button{CustomID: unlinkID, Label: "リンク解除", Style: discordgo.SecondaryButton, Disabled: !ready, Emoji: discordgo.ComponentEmoji{Name: X}}
	return []discordgo.MessageComponent{
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{menu}},
		discordgo.ActionsRow{Components: []discordgo.MessageComponent{unlink}},
	}
}

func (dgs *GameState) selfNameLinkComponents() []discordgo.MessageComponent {
	if dgs == nil || !dgs.CaptureConnected {
		return []discordgo.MessageComponent{}
	}
	return nameLinkRows(selfNameSelectID, selfNameUnlinkID, dgs.nameLinkOptions(""), dgs.nameLinkReady())
}

func (dgs *GameState) hostNameLinkComponents(starterID, targetID string) []discordgo.MessageComponent {
	suffix := ":" + starterID + ":" + targetID + ":" + dgs.ConnectCode
	return nameLinkRows(hostNameSelectID+suffix, hostNameUnlinkID+suffix, dgs.nameLinkOptions(targetID), dgs.nameLinkReady())
}

func (dgs *GameState) resolveNameLink(token, targetID string) (amongus.PlayerData, bool) {
	for _, option := range dgs.nameLinkOptions(targetID) {
		if option.Value == token {
			player, found := dgs.GameData.PlayerData[option.Label]
			return player, found
		}
	}
	return amongus.UnlinkedPlayer, false
}

func (bot *Bot) handleNameLinkControl(i *discordgo.InteractionCreate, g *discordgo.Guild, sett *settings.GuildSettings) *discordgo.InteractionResponse {
	if i == nil || i.Member == nil || i.Member.User == nil || g == nil {
		return command.PrivateResponse(staleStartControlMessage)
	}
	data := i.MessageComponentData()
	id := data.CustomID
	actorID := i.Member.User.ID
	targetID := actorID
	self := id == selfNameSelectID || id == selfNameUnlinkID
	unlink := id == selfNameUnlinkID
	code := ""
	if !self {
		parts := strings.Split(id, ":")
		if len(parts) != 4 || parts[1] != actorID || parts[2] == "" || parts[3] == "" {
			return command.PrivateResponse(staleStartControlMessage)
		}
		targetID, code = parts[2], parts[3]
		unlink = parts[0] == hostNameUnlinkID
		if !unlink && parts[0] != hostNameSelectID {
			return command.PrivateResponse(staleStartControlMessage)
		}
	}
	if (!unlink && (data.ComponentType != discordgo.SelectMenuComponent || len(data.Values) != 1)) ||
		(unlink && data.ComponentType != discordgo.ButtonComponent) {
		return command.PrivateResponse("リンク操作が不正です。")
	}
	gsr := GameStateRequest{GuildID: i.GuildID, TextChannel: i.ChannelID}
	lock, dgs := bot.RedisInterface.GetDiscordGameStateAndLockRetries(gsr, 5)
	if lock == nil {
		return command.DeadlockGameStateResponse(command.Link.Name, sett)
	}
	saved := false
	defer func() {
		if !saved {
			bot.RedisInterface.SetDiscordGameState(nil, lock)
		}
	}()
	if dgs == nil || !dgs.GameStateMsg.Exists() || dgs.GameStateMsg.MessageChannelID != i.ChannelID {
		return command.PrivateResponse(staleStartControlMessage)
	}
	if self {
		if i.Message == nil || !isCurrentSelfLinkPanel(dgs, i.Message.ID, i.ChannelID) {
			return command.PrivateResponse(staleStartControlMessage)
		}
	} else if !isCurrentStartControlGame(dgs, code) || dgs.GameStateMsg.LeaderID != actorID {
		return command.PrivateResponse(staleStartControlMessage)
	}
	if !dgs.nameLinkReady() {
		return command.PrivateResponse("Capture接続後、ロビーでリンク操作をしてください。")
	}
	if !isUserInTrackedVoiceChannel(g, actorID, dgs.VoiceChannel) || !isUserInTrackedVoiceChannel(g, targetID, dgs.VoiceChannel) {
		return command.PrivateResponse("対象のボイスチャンネルへ参加してから操作してください。")
	}

	var player amongus.PlayerData
	if !unlink {
		if self {
			if _, linked := linkedPlayerNameForUser(dgs, targetID); linked {
				return command.PrivateResponse("すでにリンク済みです。リンク解除後に再選択してください。")
			}
		}
		var found bool
		player, found = dgs.resolveNameLink(data.Values[0], targetID)
		if !found {
			return command.PrivateResponse("選択したプレイヤーを一意に確認できないか、すでにリンクされています。最新の一覧を確認してください。")
		}
	}
	if _, ok := dgs.UserData[targetID]; !ok {
		if _, added := dgs.checkCacheAndAddUser(g, bot.PrimarySession, targetID); !added {
			return command.PrivateResponse("Discord参加者情報を取得できませんでした。")
		}
	}
	var response *discordgo.InteractionResponse
	if unlink {
		response = command.UnlinkResponse(unlinkPlayer(dgs, targetID), targetID, sett)
	} else {
		user := dgs.UserData[targetID]
		user.Link(player)
		dgs.UserData[targetID] = user
		if err := bot.RedisInterface.AddUsernameLink(dgs.GuildID, targetID, player.Name); err != nil {
			log.Printf("Unable to save name-link history (%T)", err)
		}
		response = command.PrivateResponse("Among Usのプレイヤーにリンクしました。")
	}
	bot.RedisInterface.SetDiscordGameState(dgs, lock)
	saved = true
	bot.DispatchRefreshOrEdit(dgs, gsr, sett)
	return response
}
