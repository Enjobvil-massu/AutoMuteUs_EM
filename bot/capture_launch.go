package bot

import (
	_ "embed"
	"os"
	"regexp"
	"strings"

	"github.com/automuteus/automuteus/v8/bot/command"
	"github.com/automuteus/automuteus/v8/pkg/settings"
	"github.com/bwmarrin/discordgo"
	"github.com/gin-gonic/gin"
)

const (
	captureLaunchPath = "/open/link"
	emCaptureFlag     = "AUTOMUTEUS_EM_CAPTURE_ENABLED"
	emCaptureHost     = "amu.enjobvil.com"
)

//go:embed templates/link_em.tmpl
var emLinkTemplate string

var (
	legacyLaunchCode = regexp.MustCompile(`^[A-Za-z0-9]{8}$`)
	emLaunchCode     = regexp.MustCompile(`^[A-F0-9]{8}$`)
)

// Keep formCaptureURL as the sole source of the official URL. Only offer the
// extra link for the exact HTTPS origins understood by the isolated EM client.
func emLaunchLinks(manual, api, code string) (web, direct string) {
	// Existing Compose deployments omit the flag. Offer both links only on
	// the trusted origin below. An explicit false or invalid value opts out.
	flag, configured := os.LookupEnv(emCaptureFlag)
	if (configured && flag != "true") || !emLaunchCode.MatchString(code) {
		return "", ""
	}
	const origin = "https://" + emCaptureHost
	suffix := captureLaunchPath + "?connectCode=" + code
	if manual != origin+":443" || (api != origin+suffix && api != origin+":443"+suffix) {
		return "", ""
	}
	return api + "&client=em", "aucapture-em://" + emCaptureHost + ":443/" + code
}

func captureStartResponse(host, code, starterID string, activeGames int64, sett *settings.GuildSettings) *discordgo.InteractionResponse {
	direct, api, manual := formCaptureURL(host, code)
	emWeb, _ := emLaunchLinks(manual, api, code)
	resp := command.NewResponse(command.NewSuccess, command.NewInfo{
		Hyperlink: direct, ApiHyperlink: api, EMApiHyperlink: emWeb,
		MinimalURL: manual, ConnectCode: code, ActiveGames: activeGames,
	}, sett)
	if resp != nil && resp.Data != nil {
		resp.Data.Components = append(resp.Data.Components, stopButtonComponents(starterID, code, sett)...)
	}
	return resp
}

func registerCaptureLaunch(r *gin.Engine, bot *Bot, otherShards ...*Bot) {
	// Do not include the request URI in a panic dump on this route either.
	r.GET(captureLaunchPath, gin.RecoveryWithWriter(nil), handleGetOpenAmongUsCapture(bot, otherShards...))
}

// The two generated URLs only use literal ASCII. Parse the raw query so
// duplicate selectors or partial decodes cannot silently open the wrong app.
func parseLaunchQuery(raw string) (code string, em, ok bool) {
	if len(raw) > len("connectCode=12345678&client=em") {
		return "", false, false
	}
	for _, pair := range strings.Split(raw, "&") {
		key, value, found := strings.Cut(pair, "=")
		if !found {
			return "", false, false
		}
		switch key {
		case "connectCode":
			if code != "" || !legacyLaunchCode.MatchString(value) {
				return "", false, false
			}
			code = value
		case "client":
			if em || value != "em" {
				return "", false, false
			}
			em = true
		default:
			return "", false, false
		}
	}
	return code, em, code != "" && (!em || emLaunchCode.MatchString(code))
}

// The API runs on the first shard. Check all local workers without changing
// any worker, Redis key or timeout. This is a stale-link guard only. The
// transport must separately enforce ownership before accepting any events.
func hasSingleLocalSession(shards []*Bot, code string) bool {
	matches := 0
	for _, shard := range shards {
		if shard == nil {
			continue
		}
		shard.ChannelsMapLock.RLock()
		active := shard.EndGameChannels[code] != nil
		shard.ChannelsMapLock.RUnlock()
		if active {
			matches++
		}
	}
	return matches == 1
}
