package bot

import (
	"errors"
	"strings"
	"time"

	"github.com/automuteus/automuteus/v8/bot/command"
	"github.com/bwmarrin/discordgo"
)

// Only the start command and its three public buttons use this delivery path.
func isStartInteraction(i *discordgo.Interaction) bool {
	if i == nil {
		return false
	}
	switch data := i.Data.(type) {
	case discordgo.ApplicationCommandInteractionData:
		return i.Type == discordgo.InteractionApplicationCommand && data.Name == command.New.Name
	case discordgo.MessageComponentInteractionData:
		if i.Type != discordgo.InteractionMessageComponent {
			return false
		}
		if isNameLinkControl(data.CustomID) {
			return true
		}
		prefix, _, ok := strings.Cut(data.CustomID, ":")
		return ok && (prefix == stopButtonIDPrefix || prefix == refreshButtonIDPrefix || prefix == linkButtonIDPrefix || prefix == linkUserSelectPrefix)
	}
	return false
}

func currentStopSource(i *discordgo.Interaction, game *GameState, starter, code string) bool {
	if i == nil || i.Member == nil || i.Member.User == nil || i.Message == nil || i.Message.ID == "" ||
		i.Member.User.ID != starter || starter == "" || !isCurrentStartControlGame(game, code) {
		return false
	}
	panel := game.GameStateMsg
	return game.GuildID == i.GuildID && panel.LeaderID == starter && panel.MessageChannelID == i.ChannelID &&
		i.Message.ChannelID == i.ChannelID && i.Message.ID != panel.MessageID
}

func startFollowup(s *discordgo.Session, i *discordgo.Interaction, d *discordgo.InteractionResponseData) error {
	_, err := s.FollowupMessageCreate(i, true, &discordgo.WebhookParams{
		Content: d.Content, Components: d.Components, Embeds: d.Embeds, Flags: d.Flags,
		AllowedMentions: d.AllowedMentions, Files: d.Files, TTS: d.TTS,
	})
	return err
}

// An ephemeral initial response cannot become public through an edit. Only
// create a public followup once the command has returned its final visibility.
func deliverStartResponse(s *discordgo.Session, i *discordgo.Interaction, results <-chan *discordgo.InteractionResponse, wait <-chan time.Time) error {
	var resp *discordgo.InteractionResponse
	component := i.Type == discordgo.InteractionMessageComponent
	acknowledged := false
	var ackErr error
	select {
	case resp = <-results:
	case <-wait:
		pending := command.PrivateResponse("処理中です。少しだけお待ちください。")
		if component {
			pending = &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}
		}
		ackErr = s.InteractionRespond(i, pending)
		acknowledged = ackErr == nil
		resp = <-results
	}
	if resp == nil {
		return ackErr
	}
	if component && resp.Type == discordgo.InteractionResponseDeferredMessageUpdate &&
		strings.HasPrefix(i.MessageComponentData().CustomID, stopButtonIDPrefix+":") {
		if !acknowledged && ackErr == nil {
			ackErr = s.InteractionRespond(i, resp)
		}
		// The end request was already accepted. Clean up even if the ACK timed out.
		if err := removeStartPanel(s, i); err != nil {
			return err
		}
		return ackErr
	}
	if ackErr != nil {
		return ackErr
	}
	if !acknowledged {
		return s.InteractionRespond(i, resp)
	}
	data := resp.Data
	if data == nil {
		return nil
	}
	if component {
		return startFollowup(s, i, data)
	}
	if data.Flags&discordgo.MessageFlagsEphemeral != 0 {
		_, err := s.InteractionResponseEdit(i, &discordgo.WebhookEdit{
			Content: &data.Content, Components: &data.Components, Embeds: &data.Embeds,
			AllowedMentions: data.AllowedMentions, Files: data.Files,
		})
		return err
	}
	if err := startFollowup(s, i, data); err != nil {
		msg := "起動画面を送信できませんでした。ゲームの状態を確認してください。"
		_, _ = s.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &msg})
		return err
	}
	return s.InteractionResponseDelete(i)
}

func removeStartPanel(s *discordgo.Session, i *discordgo.Interaction) error {
	if i.Message == nil || i.Message.ID == "" || i.Message.ChannelID != i.ChannelID {
		return errors.New("missing start message")
	}
	// The component's new token also covers legacy ephemeral panels. Never
	// retain a /start token or search channel history for messages to delete.
	if i.Message.Flags&discordgo.MessageFlagsEphemeral == 0 {
		err := s.ChannelMessageDelete(i.ChannelID, i.Message.ID)
		if err == nil || unknownStartMessage(err) {
			return nil
		}
	}
	err := s.InteractionResponseDelete(i)
	if err == nil || unknownStartMessage(err) {
		return nil
	}
	text := "停止を受け付けました。"
	empty := []discordgo.MessageComponent{}
	_, editErr := s.InteractionResponseEdit(i, &discordgo.WebhookEdit{Content: &text, Components: &empty})
	if editErr == nil || unknownStartMessage(editErr) {
		return nil
	}
	_ = startFollowup(s, i, command.PrivateResponse("停止を受け付けましたが、起動画面を削除できませんでした。チャンネルの権限を確認してください。").Data)
	return err
}

func unknownStartMessage(err error) bool {
	var api *discordgo.RESTError
	return errors.As(err, &api) && api.Message != nil && api.Message.Code == discordgo.ErrCodeUnknownMessage
}
