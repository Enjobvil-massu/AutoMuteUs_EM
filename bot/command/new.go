package command

import (
	"fmt"
	"strings"

	"github.com/automuteus/automuteus/v8/pkg/settings"
	"github.com/bwmarrin/discordgo"
	"github.com/nicksnyder/go-i18n/v2/i18n"
)

type NewStatus int

const (
	NewSuccess NewStatus = iota
	NewNoVoiceChannel
	NewLockout
)

type NewInfo struct {
	Hyperlink      string
	MinimalURL     string
	ApiHyperlink   string
	EMApiHyperlink string
	ConnectCode    string
	ActiveGames    int64
}

// /new → /start にリネーム済み
var New = discordgo.ApplicationCommand{
	Name:        "start",
	Description: "オートミュートを開始します",
}

func NewResponse(status NewStatus, info NewInfo, sett *settings.GuildSettings) *discordgo.InteractionResponse {
	var content string

	// /start  は成功時に起動リンクと接続情報をチャンネルに公開します。
	flags := discordgo.MessageFlagsEphemeral

	switch status {
	case NewSuccess:
		flags = 0
		host := strings.TrimSpace(info.MinimalURL)
		host = strings.TrimSuffix(host, ":443")

		launchText := "現在利用できません。下のホストとコードを手動入力してください。"
		if isHTTPURL(info.ApiHyperlink) {
			launchText = fmt.Sprintf(
				"[AmongUsCaptureを起動・接続する](%s)\n※起動しない場合は、下の情報を手動入力してください。",
				strings.TrimSpace(info.ApiHyperlink),
			)
		}

		dualLaunch := strings.HasPrefix(info.ApiHyperlink, "https://") && info.EMApiHyperlink == info.ApiHyperlink+"&client=em"
		if dualLaunch {
			launchText = fmt.Sprintf(
				"ホストまたは代表者1人が、どちらか一方の説明をクリックしてください。\n"+
					"🟢 [本家版　バニラ・公式色のホストMOD向け](%s)\n"+
					"🔵 [EM版　SNR・NoS対応を開発中（現在は起動確認のみ）](%s)\n"+
					"起動しない場合は、使用するCaptureに下のホストとコードを入力してください。",
				info.ApiHyperlink, info.EMApiHyperlink,
			)
		}

		// ホストとコードは、選択しやすい独立したコードブロックで表示します。
		content = fmt.Sprintf(
			"✅ **AutoMuteUsを開始しました**\n\n"+
				"🔗 **自動起動**\n%s\n\n"+
				"🔗 **ホスト**\n```text\n%s\n```\n"+
				"🔗 **コード**\n```text\n%s\n```\n"+
				"接続後に固まる場合は、AmongUsCaptureを再起動して再度【登録】を押してください。",
			launchText,
			host,
			strings.TrimSpace(info.ConnectCode),
		)

		if dualLaunch {
			content += "\n🟡 Captureの接続を待っています。"
		}

	case NewNoVoiceChannel:
		content = sett.LocalizeMessage(&i18n.Message{
			ID:    "commands.new.nochannel",
			Other: "ゲームを開始する前に、ボイスチャンネルへ参加してください。",
		})

	case NewLockout:
		content = sett.LocalizeMessage(&i18n.Message{
			ID: "commands.new.lockout",
			Other: "現在、起動中のゲーム数が多いため、新しいゲームを開始できません。\n" +
				"数分待ってから、もう一度 /start を実行してください。\n" +
				"現在のゲーム数: {{.Games}}",
		}, map[string]interface{}{
			"Games": fmt.Sprintf("%d/%d", info.ActiveGames, DefaultMaxActiveGames),
		})

		// ロックアウト警告も従来どおり公開メッセージにします。
		flags = discordgo.MessageFlags(0)
	}

	return &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{
			Flags:   flags,
			Content: content,
		},
	}
}

func isHTTPURL(value string) bool {
	value = strings.TrimSpace(value)
	return strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "http://")
}
