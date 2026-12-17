package bot

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/automuteus/automuteus/v8/bot/command"
	"github.com/automuteus/automuteus/v8/pkg/settings"
	"github.com/gin-gonic/gin"
)

const (
	launchTestHost = "https://amu.enjobvil.com"
	launchTestCode = "ABC12345"
	launchTestPath = "/open/link?connectCode=ABC12345"
	launchTestEM   = launchTestPath + "&client=em"
)

func launchRequest(router http.Handler, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func launchTarget(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("unexpected launch page status or privacy headers (%d)", rec.Code)
	}
	// html/template escapes forward slashes in JS string literals.
	match := regexp.MustCompile(`window\.location = ("[^"]+");`).FindAllStringSubmatch(rec.Body.String(), -1)
	var destination string
	if len(match) != 1 || json.Unmarshal([]byte(match[0][1]), &destination) != nil {
		t.Fatal("expected one valid launch target")
	}
	return destination
}

func TestCaptureLaunchDuplicateAndMalformedRequests(t *testing.T) {
	t.Setenv(emCaptureFlag, "true")
	t.Setenv("API_SERVER_URL", launchTestHost)
	b := &Bot{url: launchTestHost}
	b.registerEndGameChannel(launchTestCode, make(chan EndGameMessage, 1))
	r := newAPIEngine()
	registerCaptureLaunch(r, b)
	for _, query := range []string{
		"", "connectCode=", "connectCode=1234567", "connectCode=123456789",
		"client=em", "connectCode=ABC12345&client=", "connectCode=ABC12345&client=NO",
		"connectCode=ABC12345&client=EM", "connectCode=ABC12345&client=em&client=em",
		"connectCode=ABC12345&connectCode=ABC12345", "connectCode=ABC12345&client=em&insecure",
		"connectCode=ABC12345&other=1", "connectCode=ABC12345&", "connectCode=abc12345&client=em",
		"connectCode=ABCDEFGH&client=em", "connectCode=ABC1234/", "connectCode=ABC1234+",
		"connectCode=%41BC12345", "connectCode=ABC123%0a", "connectCode=ABC12345&cl%69ent=em",
		"connectCode=ABC12345;client=em", "connectCode=ABC12345&client", "connectCode=" + strings.Repeat("0", 4096),
	} {
		rec := launchRequest(r, "/open/link?"+query)
		if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "aucapture") ||
			strings.Contains(rec.Body.String(), launchTestCode) {
			t.Fatalf("malformed query returned %d or exposed a target", rec.Code)
		}
	}
}

func TestCaptureLaunchOfficialPathIndependentOfFeatureAndWorkers(t *testing.T) {
	for _, flag := range []string{"", "false", "true", "1", "TRUE"} {
		t.Setenv(emCaptureFlag, flag)
		t.Setenv("API_SERVER_URL", launchTestHost)
		for _, tc := range []struct{ host, code, target string }{
			{launchTestHost, launchTestCode, "aucapture://amu.enjobvil.com:443/ABC12345"},
			{"https://example.invalid:8443", "ABCDEFGH", "aucapture://example.invalid:8443/ABCDEFGH"},
			{"http://localhost:8123", "1234abcd", "aucapture://localhost:8123/1234abcd?insecure"},
		} {
			r := newAPIEngine()
			registerCaptureLaunch(r, &Bot{url: tc.host})
			rec := launchRequest(r, "/open/link?connectCode="+tc.code)
			if launchTarget(t, rec) != tc.target {
				t.Fatal("official target changed")
			}
		}
	}
}

func inlineLaunchURLs(t *testing.T, content string) []string {
	t.Helper()
	links := regexp.MustCompile(`\[([^\]\n]+)\]\((https://[^)\s]+)\)`).FindAllStringSubmatch(content, -1)
	if len(links) != 2 || links[0][1] != "公式オートミュートキャプチャーを起動・接続する" ||
		links[1][1] != "お～とみゅ～ときゃぷちゃ～(AutoMuteCapture_EM)を起動・接続する" {
		t.Fatal("expected exactly two clickable launch descriptions")
	}
	if !strings.Contains(content, "🔗 **自動起動**\n"+links[0][0]+"\n\n"+links[1][0]+"\n\n") {
		t.Fatal("both links must appear directly below the heading in order")
	}
	return []string{links[0][2], links[1][2]}
}

func TestCaptureLaunchComposeDefault(t *testing.T) {
	t.Setenv(emCaptureFlag, "false") // restore the original value on cleanup
	if err := os.Unsetenv(emCaptureFlag); err != nil {
		t.Fatal(err)
	}
	t.Setenv("API_SERVER_URL", launchTestHost)
	b := &Bot{url: launchTestHost}
	r := newAPIEngine()
	registerCaptureLaunch(r, b)
	for _, code := range []string{"0000CAFE", "F00D1234"} {
		b.registerEndGameChannel(code, make(chan EndGameMessage, 1))
		reply := captureStartResponse(b.url, code, "starter", 1, &settings.GuildSettings{})
		links := inlineLaunchURLs(t, reply.Data.Content)
		path := "/open/link?connectCode=" + code
		if links[0] != b.url+path || links[1] != b.url+path+"&client=em" {
			t.Fatal("wrong session or client in a launch link")
		}
		for index, scheme := range []string{"aucapture://", "aucapture-em://"} {
			rec := launchRequest(r, strings.TrimPrefix(links[index], b.url))
			if launchTarget(t, rec) != scheme+"amu.enjobvil.com:443/"+code {
				t.Fatal("link did not open the intended client for this session")
			}
		}
		if !b.signalEndGame(code) || launchRequest(r, path+"&client=em").Code != http.StatusGone {
			t.Fatal("old EM link remained available")
		}
	}
}

func TestCaptureLaunchDualStartAndSessionLifecycle(t *testing.T) {
	t.Setenv(emCaptureFlag, "true")
	t.Setenv("API_SERVER_URL", launchTestHost+"/")
	sett := &settings.GuildSettings{}
	resp := captureStartResponse(launchTestHost, launchTestCode, "starter", 1, sett)
	if resp.Data.Flags != 0 || len(resp.Data.Components) != 1 || len(resp.Data.Embeds) != 0 {
		t.Fatal("dual launch must be public with only the control row and copyable text")
	}
	for _, fragment := range []string{"公式版", "EM版", "起動確認のみ", "Captureの接続状況は参加者一覧で確認してください", "```text\n" + launchTestHost + "\n```", "```text\n" + launchTestCode + "\n```"} {
		if !strings.Contains(resp.Data.Content, fragment) {
			t.Error("missing instructions or copyable host/code")
		}
	}
	if strings.Contains(resp.Data.Content, "aucapture:") || strings.Contains(resp.Data.Content, "aucapture-em:") {
		t.Fatal("direct protocol URI in Discord")
	}
	controls := stopButtonComponents("starter", launchTestCode, sett)
	if !reflect.DeepEqual(resp.Data.Components, controls) {
		t.Fatal("starter control IDs or labels changed")
	}
	links := inlineLaunchURLs(t, resp.Data.Content)
	if links[0] != launchTestHost+launchTestPath || links[1] != launchTestHost+launchTestEM {
		t.Fatal("wrong launch URL or reversed editions")
	}
	owner := &Bot{url: launchTestHost}
	api := &Bot{url: launchTestHost}
	r := newAPIEngine()
	registerCaptureLaunch(r, api, owner)
	verifyRejected := func(want int) {
		t.Helper()
		rec := launchRequest(r, launchTestEM)
		if rec.Code != want || strings.Contains(rec.Body.String(), launchTestCode) || strings.Contains(rec.Body.String(), "aucapture:") ||
			strings.Contains(rec.Body.String(), "aucapture-em:") {
			t.Fatalf("invalid EM fallback: %d", rec.Code)
		}
	}
	verifyRejected(http.StatusGone)
	worker := make(chan EndGameMessage, 1)
	owner.registerEndGameChannel(launchTestCode, worker)
	for _, path := range []string{launchTestEM, "/open/link?client=em&connectCode=ABC12345"} {
		rec := launchRequest(r, path)
		if launchTarget(t, rec) != "aucapture-em://amu.enjobvil.com:443/ABC12345" || !strings.Contains(rec.Body.String(), "未導入") {
			t.Fatal("EM launch or manual guidance missing")
		}
	}
	api.registerEndGameChannel(launchTestCode, make(chan EndGameMessage, 1))
	verifyRejected(http.StatusGone)
	api.signalEndGame(launchTestCode)
	if len(worker) != 0 || !owner.signalEndGame(launchTestCode) {
		t.Fatal("launch changed game lifecycle")
	}
	verifyRejected(http.StatusGone)
	if launchTarget(t, launchRequest(r, launchTestPath)) != "aucapture://amu.enjobvil.com:443/ABC12345" {
		t.Fatal("official page must stay independent of EM state")
	}
}

func TestCaptureLaunchOptOutAndFallback(t *testing.T) {
	for _, tc := range []struct{ name, flag, host, api string }{
		{"explicit empty", "", launchTestHost, launchTestHost},
		{"off", "false", launchTestHost, launchTestHost},
		{"invalid flag", "1", launchTestHost, launchTestHost},
		{"manual only", "true", launchTestHost, ""},
		{"non https", "true", "http://amu.enjobvil.com", launchTestHost},
		{"nonstandard port", "true", launchTestHost + ":8443", launchTestHost},
		{"unsupported gateway", "true", "https://other.invalid", launchTestHost},
		{"invalid public origin", "true", launchTestHost, "https://amu.enjobvil.com.other.invalid"},
		{"userinfo", "true", launchTestHost, "https://user@amu.enjobvil.com"},
		{"query", "true", launchTestHost, launchTestHost + "?x=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(emCaptureFlag, tc.flag)
			t.Setenv("API_SERVER_URL", tc.api)
			sett := &settings.GuildSettings{}
			direct, api, manual := formCaptureURL(tc.host, launchTestCode)
			want := command.NewResponse(command.NewSuccess, command.NewInfo{Hyperlink: direct, ApiHyperlink: api, MinimalURL: manual, ConnectCode: launchTestCode}, sett)
			want.Data.Components = stopButtonComponents("starter", launchTestCode, sett)
			got := captureStartResponse(tc.host, launchTestCode, "starter", 1, sett)
			if !reflect.DeepEqual(got, want) {
				t.Fatal("unexpected change to the original start message")
			}
			b := &Bot{url: tc.host}
			b.registerEndGameChannel(launchTestCode, make(chan EndGameMessage, 1))
			r := newAPIEngine()
			registerCaptureLaunch(r, b)
			rec := launchRequest(r, launchTestEM)
			if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), launchTestCode) ||
				strings.Contains(rec.Body.String(), "aucapture") {
				t.Fatal("disabled EM launch must not open either app")
			}
		})
	}
}

func TestCaptureLaunchAccessLog(t *testing.T) {
	var logs bytes.Buffer
	old := gin.DefaultWriter
	gin.DefaultWriter = &logs
	defer func() { gin.DefaultWriter = old }()
	r := newAPIEngine()
	registerCaptureLaunch(r, &Bot{url: launchTestHost})
	r.GET("/ordinary", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	launchRequest(r, launchTestPath)
	launchRequest(r, launchTestEM)
	launchRequest(r, launchTestPath+"&client=invalid")
	launchRequest(r, "/ordinary")
	if strings.Contains(logs.String(), launchTestCode) || !strings.Contains(logs.String(), "/ordinary") {
		t.Fatal("sensitive route was logged or normal route logging changed")
	}
}
