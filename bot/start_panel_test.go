package bot

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/automuteus/automuteus/v8/bot/command"
	"github.com/automuteus/automuteus/v8/pkg/settings"
	"github.com/bwmarrin/discordgo"
)

type startCall struct{ method, path, body string }

func startInteractionForTest(custom string) *discordgo.Interaction {
	i := &discordgo.Interaction{ID: "111", AppID: "222", Token: "test-token", GuildID: "333", ChannelID: "444",
		Member: &discordgo.Member{User: &discordgo.User{ID: "555"}},
		Type:   discordgo.InteractionApplicationCommand, Data: discordgo.ApplicationCommandInteractionData{Name: command.New.Name}}
	if custom != "" {
		i.Type = discordgo.InteractionMessageComponent
		i.Data = discordgo.MessageComponentInteractionData{CustomID: custom + ":555:" + launchTestCode}
		i.Message = &discordgo.Message{ID: "666", ChannelID: i.ChannelID}
	}
	return i
}

func sendStartForTest(t *testing.T, i *discordgo.Interaction, resp *discordgo.InteractionResponse, slow bool, deleteCode int) []startCall {
	t.Helper()
	if !isStartInteraction(i) {
		t.Fatal("interaction missed by start handler")
	}
	s, err := discordgo.New("Bot synthetic")
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan *discordgo.InteractionResponse, 1)
	timeout := make(chan time.Time, 1)
	if slow {
		timeout <- time.Time{}
	} else {
		results <- resp
	}
	var calls []startCall
	s.Client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		calls = append(calls, startCall{r.Method, r.URL.Path, string(body)})
		if slow && len(calls) == 1 {
			results <- resp
		}
		status, reply := 200, `{"id":"666","channel_id":"444"}`
		if r.Method == "DELETE" {
			status, reply = 204, ""
			if deleteCode == 403 {
				status, reply = 403, `{"code":50013,"message":"Missing permissions"}`
			}
			if deleteCode == 404 {
				status, reply = 404, `{"code":10008,"message":"Unknown message"}`
			}
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
	})
	if err := deliverStartResponse(s, i, results, timeout); err != nil {
		t.Fatal(err)
	}
	return calls
}

func TestStartDeliveryVisibility(t *testing.T) {
	for _, flag := range []string{"false", "true"} {
		t.Setenv(emCaptureFlag, flag)
		t.Setenv("API_SERVER_URL", launchTestHost)
		resp := captureStartResponse(launchTestHost, launchTestCode, "555", 1, &settings.GuildSettings{})
		for _, slow := range []bool{false, true} {
			calls := sendStartForTest(t, startInteractionForTest(""), resp, slow, 0)
			index := 0
			if slow {
				index = 1
				if len(calls) != 3 || !strings.Contains(calls[0].body, `"flags":64`) || strings.Contains(calls[0].body, launchTestCode) ||
					calls[2].method != "DELETE" || !strings.HasSuffix(calls[2].path, "/@original") {
					t.Fatalf("unexpected slow delivery %+v", calls)
				}
			} else if len(calls) != 1 {
				t.Fatal("duplicate start response")
			}
			panel := calls[index]
			if panel.method != "POST" || strings.Contains(panel.body, `"flags":64`) || !strings.Contains(panel.body, launchTestCode) ||
				!strings.Contains(panel.body, "/open/link") || !strings.Contains(panel.body, "stop-game:555:") ||
				strings.Contains(panel.body, "client=em") != (flag == "true") {
				t.Fatalf("wrong public panel %+v", panel)
			}
		}
	}
	calls := sendStartForTest(t, startInteractionForTest(""), command.PrivateResponse("denied"), true, 0)
	if len(calls) != 2 || calls[1].method != "PATCH" || !strings.Contains(calls[0].body, `"flags":64`) {
		t.Fatalf("private error leaked %+v", calls)
	}
}

func TestStartStopSource(t *testing.T) {
	game := &GameState{GuildID: "333", ConnectCode: launchTestCode, GameStateMsg: GameStateMessage{MessageChannelID: "444", MessageID: "777", LeaderID: "555"}}
	i := startInteractionForTest(stopButtonIDPrefix)
	if !currentStopSource(i, game, "555", launchTestCode) {
		t.Fatal("current starter rejected")
	}
	if currentStopSource(i, game, "555", "00000000") || currentStopSource(i, game, "other", launchTestCode) || currentStopSource(i, nil, "555", launchTestCode) {
		t.Fatal("invalid session accepted")
	}
	for _, change := range []func(*discordgo.Interaction){
		func(i *discordgo.Interaction) { i.Member.User.ID = "other" },
		func(i *discordgo.Interaction) { i.Message.ID = "777" },
		func(i *discordgo.Interaction) { i.ChannelID = "other" },
		func(i *discordgo.Interaction) { i.Message.ChannelID = "other" },
		func(i *discordgo.Interaction) { i.GuildID = "other" },
		func(i *discordgo.Interaction) { i.Message = nil },
	} {
		i = startInteractionForTest(stopButtonIDPrefix)
		change(i)
		if currentStopSource(i, game, "555", launchTestCode) {
			t.Fatal("unrelated message accepted")
		}
	}
}

func TestStartStopDeletion(t *testing.T) {
	stop := &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredMessageUpdate}
	for _, slow := range []bool{false, true} {
		for _, code := range []int{0, 404} {
			calls := sendStartForTest(t, startInteractionForTest(stopButtonIDPrefix), stop, slow, code)
			if len(calls) != 2 || !strings.Contains(calls[0].body, `"type":6`) ||
				calls[1].method != "DELETE" || !strings.HasSuffix(calls[1].path, "/channels/444/messages/666") {
				t.Fatalf("wrong deletion %+v", calls)
			}
		}
		for _, prefix := range []string{stopButtonIDPrefix, linkButtonIDPrefix, refreshButtonIDPrefix} {
			calls := sendStartForTest(t, startInteractionForTest(prefix), command.PrivateResponse("denied"), slow, 0)
			for _, call := range calls {
				if call.method != "POST" {
					t.Fatal("denied action changed message")
				}
			}
			if !strings.Contains(calls[len(calls)-1].body, `"flags":64`) {
				t.Fatal("private control result leaked")
			}
		}
	}
	calls := sendStartForTest(t, startInteractionForTest(stopButtonIDPrefix), stop, false, 403)
	if len(calls) != 4 || calls[3].method != "PATCH" || !strings.Contains(calls[3].body, `"components":[]`) ||
		strings.Contains(calls[3].body, launchTestCode) || strings.Contains(calls[3].body, "/open/link") {
		t.Fatalf("failed to redact %+v", calls)
	}
	legacy := startInteractionForTest(stopButtonIDPrefix)
	legacy.Message.Flags = discordgo.MessageFlagsEphemeral
	calls = sendStartForTest(t, legacy, stop, false, 0)
	if len(calls) != 2 || calls[1].method != "DELETE" || !strings.HasSuffix(calls[1].path, "/@original") {
		t.Fatal("wrong legacy deletion")
	}
}
