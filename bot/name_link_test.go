package bot

import (
	"encoding/json"
	"testing"

	"github.com/automuteus/automuteus/v8/pkg/amongus"
	"github.com/automuteus/automuteus/v8/pkg/game"
	"github.com/bwmarrin/discordgo"
)

func nameLinkTestGame() *GameState {
	dgs := NewDiscordGameState("guild")
	dgs.ConnectCode = "ABC12345"
	dgs.CaptureConnected = true
	dgs.GameData.Phase = game.LOBBY
	dgs.GameData.Room = "ROOM"
	dgs.GameData.PlayerData["B"] = amongus.PlayerData{Name: "B", Color: 55}
	dgs.GameData.PlayerData["A"] = amongus.PlayerData{Name: "A", Color: 55}
	return dgs
}

func TestNameLinkRowsAndHostTarget(t *testing.T) {
	dgs := nameLinkTestGame()
	for _, rows := range [][]discordgo.MessageComponent{dgs.selfNameLinkComponents(), dgs.hostNameLinkComponents("host", "target")} {
		if len(rows) != 2 {
			t.Fatalf("rows = %d, want 2", len(rows))
		}
		first := rows[0].(discordgo.ActionsRow)
		second := rows[1].(discordgo.ActionsRow)
		if len(first.Components) != 1 || len(second.Components) != 1 {
			t.Fatal("expected exactly one menu and one separate button")
		}
		menu := first.Components[0].(discordgo.SelectMenu)
		unlink := second.Components[0].(discordgo.Button)
		if menu.Disabled || len(menu.Options) != 2 || menu.Options[0].Label != "A" || menu.Options[1].Label != "B" {
			t.Fatalf("unexpected menu: %+v", menu)
		}
		if unlink.Label != "リンク解除" || unlink.Disabled {
			t.Fatal("expected an enabled unlink button below the menu")
		}
		if !isNameLinkControl(menu.CustomID) || !isNameLinkControl(unlink.CustomID) {
			t.Fatal("component is not routed to the name-link handler")
		}
	}
}

func TestNameLinkRejectsStaleAndClaimedOptions(t *testing.T) {
	dgs := nameLinkTestGame()
	token := dgs.nameLinkToken("A")
	if player, ok := dgs.resolveNameLink(token, "target"); !ok || player.Name != "A" {
		t.Fatal("valid selection rejected")
	}
	dgs.UserData["other"] = UserData{InGameName: "a"}
	if _, ok := dgs.resolveNameLink(token, "target"); ok {
		t.Fatal("claimed name accepted")
	}
	if _, ok := dgs.resolveNameLink(token, "other"); !ok {
		t.Fatal("host cannot select the target's existing name")
	}
	delete(dgs.UserData, "other")
	dgs.GameData.PlayerData["a"] = amongus.PlayerData{Name: "a"}
	if _, ok := dgs.resolveNameLink(token, "target"); ok {
		t.Fatal("ambiguous name accepted")
	}
	delete(dgs.GameData.PlayerData, "a")
	dgs.GameData.Room = "OTHER"
	if _, ok := dgs.resolveNameLink(token, "target"); ok {
		t.Fatal("old-room token accepted")
	}
	token = dgs.nameLinkToken("A")
	delete(dgs.GameData.PlayerData, "A")
	if _, ok := dgs.resolveNameLink(token, "target"); ok {
		t.Fatal("departed player accepted")
	}
}

func TestNameLinkHiddenDuringGameAndDisconnect(t *testing.T) {
	dgs := nameLinkTestGame()
	dgs.GameData.Phase = game.TASKS
	rows := dgs.selfNameLinkComponents()
	menu := rows[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	unlink := rows[1].(discordgo.ActionsRow).Components[0].(discordgo.Button)
	if !menu.Disabled || !unlink.Disabled || len(menu.Options) != 1 || menu.Options[0].Value != "unavailable" {
		t.Fatal("game-time player choices or operations exposed")
	}
	dgs.CaptureConnected = false
	if len(dgs.selfNameLinkComponents()) != 0 {
		t.Fatal("controls shown without Capture")
	}
}

func TestNameLinkSerializedComponentEmoji(t *testing.T) {
	dgs := nameLinkTestGame()
	cases := []struct {
		name string
		rows []discordgo.MessageComponent
	}{
		{"self", dgs.selfNameLinkComponents()},
		{"host", dgs.hostNameLinkComponents("host", "target")},
		{"empty", nameLinkRows(selfNameSelectID, selfNameUnlinkID, nil, true)},
		{"disabled", nameLinkRows(selfNameSelectID, selfNameUnlinkID, nil, false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.rows)
			if err != nil {
				t.Fatal(err)
			}
			type wireEmoji struct {
				Name string `json:"name"`
			}
			type wireComponent struct {
				Emoji   wireEmoji `json:"emoji"`
				Options []struct {
					Emoji wireEmoji `json:"emoji"`
				} `json:"options"`
			}
			var rows []struct {
				Components []wireComponent `json:"components"`
			}
			if err := json.Unmarshal(raw, &rows); err != nil {
				t.Fatal(err)
			}
			if len(rows) != 2 || len(rows[0].Components) != 1 || len(rows[1].Components) != 1 {
				t.Fatalf("invalid wire layout: %s", raw)
			}
			options := rows[0].Components[0].Options
			if len(options) == 0 {
				t.Fatal("no select options")
			}
			for _, opt := range options {
				if opt.Emoji.Name != "👤" {
					t.Fatalf("invalid option emoji: %s", raw)
				}
			}
			if rows[1].Components[0].Emoji.Name != X {
				t.Fatalf("invalid unlink emoji: %s", raw)
			}
		})
	}
}
