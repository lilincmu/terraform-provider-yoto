package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/lilincmu/terraform-provider-yoto/internal/auth"
	"github.com/lilincmu/terraform-provider-yoto/internal/fakeyoto"
)

var factories = map[string]func() (tfprotov6.ProviderServer, error){
	"yoto": providerserver.NewProtocol6WithError(New("test")()),
}

type env struct {
	fake *fakeyoto.Server
	dir  string
}

// setup starts a fake API, writes a credentials file with a valid token and
// points the provider at both via environment variables.
func setup(t *testing.T) *env {
	t.Helper()
	fake := fakeyoto.New("test-token")
	t.Cleanup(fake.Close)
	dir := t.TempDir()
	creds := filepath.Join(dir, "credentials.json")
	if err := auth.WriteCredentials(creds, &auth.Credentials{
		ClientID: "cid", AccessToken: "test-token", RefreshToken: "rt", ExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("YOTO_API_URL", fake.URL)
	t.Setenv("YOTO_AUTH_URL", fake.URL)
	t.Setenv("YOTO_CREDENTIALS_FILE", creds)
	t.Setenv("YOTO_RETRY_BASE_MS", "1")
	for name, content := range map[string]string{
		"story1.mp3": "story one audio", "story2.mp3": "story two audio, longer", "story3.mp3": "story three",
		"cover.png": "png cover bytes", "moon.png": "png icon bytes",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Forward slashes: the path is interpolated into HCL strings, where a
	// Windows backslash would start an escape sequence.
	return &env{fake: fake, dir: filepath.ToSlash(dir)}
}

func (e *env) cardConfig(title string, extraChapter bool, allowDelete bool) string {
	extra := ""
	if extraChapter {
		extra = `
    {
      title = "Story three"
      tracks = [{ title = "Story three", audio = yoto_audio.story3 }]
    },`
	}
	return fmt.Sprintf(`
provider "yoto" {}

resource "yoto_audio" "story1" { file = "%[1]s/story1.mp3" }
resource "yoto_audio" "story2" { file = "%[1]s/story2.mp3" }
resource "yoto_audio" "story3" { file = "%[1]s/story3.mp3" }

resource "yoto_cover_image" "cover" { file = "%[1]s/cover.png" }
resource "yoto_icon" "moon" { file = "%[1]s/moon.png" }

resource "yoto_card" "bedtime" {
  title        = %[2]q
  description  = "Stories for sleepy heads"
  cover_url    = yoto_cover_image.cover.media_url
  allow_delete = %[4]t
  config = {
    autoadvance = "next"
  }
  chapters = [
    {
      title  = "Story one"
      icon   = yoto_icon.moon.icon
      tracks = [{ title = "Story one", audio = yoto_audio.story1 }]
    },%[3]s
    {
      title = "Story two"
      tracks = [
        { title = "Part 1", audio = yoto_audio.story2 },
        { title = "Radio", stream_url = "https://radio.example.com/live.mp3", format = "mp3" },
      ]
    },
  ]
}
`, e.dir, title, extra, allowDelete)
}

func TestCardLifecycle(t *testing.T) {
	e := setup(t)
	var cardID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: func(*terraform.State) error {
			// allow_delete = false: destroy must leave the card on Yoto.
			if c := e.fake.Card(cardID); c == nil || c["deleted"] == true {
				return fmt.Errorf("card %s was deleted although allow_delete = false", cardID)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: e.cardConfig("Bedtime stories", false, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr("yoto_audio.story1", "track_url", regexp.MustCompile(`^yoto:#[A-Za-z0-9_-]{43}$`)),
					resource.TestCheckResourceAttr("yoto_audio.story1", "channels", "stereo"),
					resource.TestCheckResourceAttr("yoto_audio.story1", "format", "opus"),
					resource.TestMatchResourceAttr("yoto_audio.story1", "source_hash", regexp.MustCompile(`^sha256:`)),
					resource.TestMatchResourceAttr("yoto_icon.moon", "icon", regexp.MustCompile(`^yoto:#.{43}$`)),
					resource.TestCheckResourceAttr("yoto_card.bedtime", "title", "Bedtime stories"),
					resource.TestCheckResourceAttr("yoto_card.bedtime", "chapters.#", "2"),
					resource.TestCheckResourceAttr("yoto_card.bedtime", "config.resume_timeout", "2592000"),
					resource.TestCheckResourceAttr("yoto_card.bedtime", "total_duration", fmt.Sprint(len("story one audio")+len("story two audio, longer"))),
					func(s *terraform.State) error {
						cardID = s.RootModule().Resources["yoto_card.bedtime"].Primary.ID
						c := e.fake.Card(cardID)
						if c == nil {
							return fmt.Errorf("card not stored")
						}
						chs := c["content"].(map[string]any)["chapters"].([]any)
						tr := chs[1].(map[string]any)["tracks"].([]any)
						if tr[1].(map[string]any)["type"] != "stream" || tr[1].(map[string]any)["key"] != "02" {
							return fmt.Errorf("bad stream track: %v", tr[1])
						}
						// Simulate settings changed in the Yoto app.
						e.fake.Mutate(cardID, func(card map[string]any) {
							card["content"].(map[string]any)["editSettings"] = map[string]any{"editKeys": true}
							card["metadata"].(map[string]any)["category"] = "stories"
							card["shareLimit"] = 3
						})
						return nil
					},
				),
			},
			{
				// Rename and insert a chapter: in-place update, app settings kept.
				Config:           e.cardConfig("Bedtime stories v2", true, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []planCheck{expectUpdateInPlace("yoto_card.bedtime")}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("yoto_card.bedtime", "chapters.#", "3"),
					resource.TestCheckResourceAttr("yoto_card.bedtime", "chapters.1.title", "Story three"),
					func(s *terraform.State) error {
						if got := s.RootModule().Resources["yoto_card.bedtime"].Primary.ID; got != cardID {
							return fmt.Errorf("card id changed %s -> %s", cardID, got)
						}
						c := e.fake.Card(cardID)
						content := c["content"].(map[string]any)
						if content["editSettings"] == nil || c["metadata"].(map[string]any)["category"] != "stories" || c["shareLimit"] == nil {
							return fmt.Errorf("unmanaged fields lost: %v", c)
						}
						if c["title"] != "Bedtime stories v2" {
							return fmt.Errorf("title not updated")
						}
						chs := content["chapters"].([]any)
						if chs[2].(map[string]any)["key"] != "03" {
							return fmt.Errorf("keys not positional")
						}
						return nil
					},
				),
			},
			{
				ResourceName:      "yoto_card.bedtime",
				ImportState:       true,
				ImportStateVerify: true,
			},
			{
				// Drift made in the app on a managed field is detected and corrected.
				PreConfig: func() {
					e.fake.Mutate(cardID, func(card map[string]any) { card["title"] = "Renamed in app" })
				},
				Config: e.cardConfig("Bedtime stories v2", true, false),
				Check: func(*terraform.State) error {
					if e.fake.Card(cardID)["title"] != "Bedtime stories v2" {
						return fmt.Errorf("drift not corrected")
					}
					return nil
				},
			},
		},
	})
}

func TestCardAllowDelete(t *testing.T) {
	e := setup(t)
	var cardID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: func(*terraform.State) error {
			if c := e.fake.Card(cardID); c == nil || c["deleted"] != true {
				return fmt.Errorf("card %s was not deleted", cardID)
			}
			return nil
		},
		Steps: []resource.TestStep{{
			Config: e.cardConfig("Delete me", false, true),
			Check: func(s *terraform.State) error {
				cardID = s.RootModule().Resources["yoto_card.bedtime"].Primary.ID
				return nil
			},
		}},
	})
}

func TestCardRemovedOutsideTerraform(t *testing.T) {
	e := setup(t)
	var cardID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: e.cardConfig("Gone", false, true),
				Check: func(s *terraform.State) error {
					cardID = s.RootModule().Resources["yoto_card.bedtime"].Primary.ID
					return nil
				},
			},
			{
				PreConfig:          func() { e.fake.Mutate(cardID, func(c map[string]any) { c["deleted"] = true }) },
				Config:             e.cardConfig("Gone", false, true),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestCardValidation(t *testing.T) {
	e := setup(t)
	bad := map[string]string{
		"both":      `tracks = [{ title = "x", stream_url = "https://a/b.mp3", format = "mp3", audio = { track_url = "yoto:#a", duration = 1, file_size = 1, format = "opus" } }]`,
		"neither":   `tracks = [{ title = "x" }]`,
		"no format": `tracks = [{ title = "x", stream_url = "https://a/b.mp3" }]`,
		"http":      `tracks = [{ title = "x", stream_url = "http://a/b.mp3", format = "mp3" }]`,
		"bad icon":  `icon = "moon.png"` + "\n" + `tracks = [{ title = "x", stream_url = "https://a/b.mp3", format = "mp3" }]`,
	}
	for name, chapter := range bad {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{{
					Config: fmt.Sprintf(`
resource "yoto_card" "x" {
  title = "x"
  chapters = [{
    title = "c"
    %s
  }]
}`, chapter),
					ExpectError: regexp.MustCompile(`(?i)(exactly one|format|https|yoto:#)`),
				}},
			})
		})
	}
	_ = e
}

func TestAudioSourceChangeReplaces(t *testing.T) {
	e := setup(t)
	cfg := fmt.Sprintf(`resource "yoto_audio" "a" { file = "%s/story1.mp3" }`, e.dir)
	var first string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: cfg, Check: func(s *terraform.State) error {
				first = s.RootModule().Resources["yoto_audio.a"].Primary.Attributes["sha256"]
				return nil
			}},
			{
				PreConfig:        func() { _ = os.WriteFile(filepath.Join(e.dir, "story1.mp3"), []byte("re-recorded story"), 0o600) },
				Config:           cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []planCheck{expectReplace("yoto_audio.a")}},
				Check: func(s *terraform.State) error {
					if s.RootModule().Resources["yoto_audio.a"].Primary.Attributes["sha256"] == first {
						return fmt.Errorf("audio not re-uploaded")
					}
					return nil
				},
			},
		},
	})
}

func TestDataSources(t *testing.T) {
	e := setup(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: e.cardConfig("Listed", false, true) + `
data "yoto_cards" "mine" { depends_on = [yoto_card.bedtime] }
data "yoto_public_icons" "space" { tag = "space" }
data "yoto_public_icons" "all" {}
`,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.yoto_cards.mine", "cards.#", "1"),
				resource.TestCheckResourceAttr("data.yoto_cards.mine", "cards.0.title", "Listed"),
				resource.TestCheckResourceAttr("data.yoto_public_icons.space", "icons.#", "2"),
				resource.TestCheckResourceAttr("data.yoto_public_icons.all", "by_title.moon", "yoto:#moonMOONmoonMOONmoonMOONmoonMOONmoonMOONmoo"),
			),
		}},
	})
}

type planCheck = plancheck.PlanCheck

func expectUpdateInPlace(addr string) planCheck {
	return plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)
}

func expectReplace(addr string) planCheck {
	return plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace)
}

func TestAudioDedupeSkipsUpload(t *testing.T) {
	e := setup(t)
	if err := os.WriteFile(filepath.Join(e.dir, "copy.mp3"), []byte("story one audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: fmt.Sprintf(`resource "yoto_audio" "a" { file = "%s/story1.mp3" }`, e.dir)},
			{
				Config: fmt.Sprintf(`
resource "yoto_audio" "a" { file = "%[1]s/story1.mp3" }
resource "yoto_audio" "b" { file = "%[1]s/copy.mp3" }`, e.dir),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrPair("yoto_audio.a", "track_url", "yoto_audio.b", "track_url"),
					func(*terraform.State) error {
						if e.fake.SkippedPuts != 1 {
							return fmt.Errorf("SkippedPuts = %d, want 1", e.fake.SkippedPuts)
						}
						return nil
					},
				),
			},
			{
				// Moving the file without changing it is an in-place no-op.
				PreConfig: func() { _ = os.Rename(filepath.Join(e.dir, "copy.mp3"), filepath.Join(e.dir, "moved.mp3")) },
				Config: fmt.Sprintf(`
resource "yoto_audio" "a" { file = "%[1]s/story1.mp3" }
resource "yoto_audio" "b" { file = "%[1]s/moved.mp3" }`, e.dir),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []planCheck{expectUpdateInPlace("yoto_audio.b")}},
			},
		},
	})
}

func TestAllowDeleteOnlyChangeSkipsAPI(t *testing.T) {
	e := setup(t)
	posts := func() int {
		n := 0
		for _, c := range e.fake.CallsSnapshot() {
			if c == "POST /content" {
				n++
			}
		}
		return n
	}
	var before int
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: e.cardConfig("Flag", false, false), Check: func(*terraform.State) error { before = posts(); return nil }},
			{
				Config: e.cardConfig("Flag", false, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("yoto_card.bedtime", "allow_delete", "true"),
					func(*terraform.State) error {
						if posts() != before {
							return fmt.Errorf("allow_delete change posted the card")
						}
						return nil
					},
				),
			},
		},
	})
}

func TestMissingLocalFileKeepsUpload(t *testing.T) {
	e := setup(t)
	cfg := fmt.Sprintf(`resource "yoto_audio" "a" { file = "%s/story3.mp3" }`, e.dir)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{Config: cfg},
			{
				PreConfig: func() { _ = os.Remove(filepath.Join(e.dir, "story3.mp3")) },
				Config:    cfg,
				PlanOnly:  true,
			},
		},
	})
}

func chapterAt(card map[string]any, i int) map[string]any {
	return card["content"].(map[string]any)["chapters"].([]any)[i].(map[string]any)
}

// Finding 1: per-chapter and per-track fields set in the app survive updates.
func TestUpdatePreservesPerChapterFields(t *testing.T) {
	e := setup(t)
	var cardID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: e.cardConfig("Per chapter", false, false),
				Check: func(s *terraform.State) error {
					cardID = s.RootModule().Resources["yoto_card.bedtime"].Primary.ID
					e.fake.Mutate(cardID, func(c map[string]any) {
						ch := c["content"].(map[string]any)["chapters"].([]any)[0].(map[string]any)
						ch["key"] = "app-1"
						ch["ambient"] = map[string]any{"defaultTrackAmbient": "#ff0000"}
						ch["availableFrom"] = "2027-01-01T00:00:00Z"
						ch["display"].(map[string]any)["extra"] = "kept"
						tr := ch["tracks"].([]any)[0].(map[string]any)
						tr["ambient"] = map[string]any{"color": "blue"}
						tr["events"] = map[string]any{"onEnd": map[string]any{"cmd": "stop"}}
					})
					return nil
				},
			},
			{
				// Title-only change, then a new chapter inserted after chapter 0.
				Config: e.cardConfig("Per chapter renamed", true, false),
				Check: func(*terraform.State) error {
					c := e.fake.Card(cardID)
					ch := chapterAt(c, 0)
					if ch["key"] != "app-1" || ch["availableFrom"] != "2027-01-01T00:00:00Z" || ch["ambient"] == nil {
						return fmt.Errorf("chapter fields lost: %v", ch)
					}
					if ch["display"].(map[string]any)["extra"] != "kept" {
						return fmt.Errorf("display fields lost: %v", ch["display"])
					}
					tr := ch["tracks"].([]any)[0].(map[string]any)
					if tr["ambient"] == nil || tr["events"] == nil {
						return fmt.Errorf("track fields lost: %v", tr)
					}
					// Chapter 1 now plays different audio, so its track starts fresh.
					tr1 := chapterAt(c, 1)["tracks"].([]any)[0].(map[string]any)
					if _, ok := tr1["events"]; ok {
						return fmt.Errorf("unexpected carried-over fields: %v", tr1)
					}
					return nil
				},
			},
		},
	})
}

func (e *env) noConfigCard(title string) string {
	return fmt.Sprintf(`
resource "yoto_audio" "story1" { file = "%s/story1.mp3" }
resource "yoto_card" "plain" {
  title    = %q
  chapters = [{ title = "One", tracks = [{ title = "One", audio = yoto_audio.story1 }] }]
}
`, e.dir, title)
}

// Without a config block, playback settings changed in the app are kept.
func TestConfigLeftAloneWithoutConfigBlock(t *testing.T) {
	e := setup(t)
	var cardID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: e.noConfigCard("Plain"),
				Check: func(s *terraform.State) error {
					cardID = s.RootModule().Resources["yoto_card.plain"].Primary.ID
					e.fake.Mutate(cardID, func(c map[string]any) {
						cfg := c["content"].(map[string]any)["config"].(map[string]any)
						cfg["autoadvance"] = "repeat"
						cfg["shuffle"] = []any{map[string]any{"start": 0, "end": 0, "limit": 1}}
					})
					return nil
				},
			},
			{Config: e.noConfigCard("Plain"), PlanOnly: true}, // no drift reported
			{
				Config: e.noConfigCard("Plain renamed"),
				Check: func(*terraform.State) error {
					cfg := e.fake.Card(cardID)["content"].(map[string]any)["config"].(map[string]any)
					if cfg["autoadvance"] != "repeat" || cfg["shuffle"] == nil {
						return fmt.Errorf("app config lost: %v", cfg)
					}
					return nil
				},
			},
		},
	})
}

// With a config block, shuffle is managed: one added in the app is removed.
func TestShuffleRemovedWhenNotConfigured(t *testing.T) {
	e := setup(t)
	var cardID string
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: e.cardConfig("Shuffle", false, false),
				Check: func(s *terraform.State) error {
					cardID = s.RootModule().Resources["yoto_card.bedtime"].Primary.ID
					return nil
				},
			},
			{
				PreConfig: func() {
					e.fake.Mutate(cardID, func(c map[string]any) {
						c["content"].(map[string]any)["config"].(map[string]any)["shuffle"] = []any{map[string]any{"start": 0, "end": 1, "limit": 1}}
					})
				},
				Config: e.cardConfig("Shuffle", false, false),
				Check: func(*terraform.State) error {
					cfg := e.fake.Card(cardID)["content"].(map[string]any)["config"].(map[string]any)
					if _, ok := cfg["shuffle"]; ok || cfg["autoadvance"] != "next" {
						return fmt.Errorf("config = %v", cfg)
					}
					return nil
				},
			},
		},
	})
}

// Finding 4: if re-reading the card after a successful POST fails, the
// apply still succeeds and the card is not tainted (so it is never
// planned for replacement, which would delete it with allow_delete).
func TestCreateReReadFailureDoesNotTaint(t *testing.T) {
	e := setup(t)
	cfg := e.cardConfig("Re-read fails", false, true)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() { e.fake.FailCardGets = 5 }, // 1 attempt + 4 retries
				Config:    cfg,
				Check: func(s *terraform.State) error {
					r := s.RootModule().Resources["yoto_card.bedtime"]
					if r.Primary.Tainted {
						return fmt.Errorf("card is tainted")
					}
					if e.fake.FailCardGets != 0 {
						return fmt.Errorf("re-read GET was not attempted")
					}
					return nil
				},
			},
			{Config: cfg, PlanOnly: true},
		},
	})
}

// Finding 3: a failed transcode is reported straight away.
func TestTranscodeFailureReported(t *testing.T) {
	e := setup(t)
	e.fake.TranscodeFail = true
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config:      fmt.Sprintf(`resource "yoto_audio" "a" { file = "%s/story1.mp3" }`, e.dir),
			ExpectError: regexp.MustCompile(`could not transcode`),
		}},
	})
}

// Regression: Yoto may store track durations/sizes that differ from the
// yoto_audio values (e.g. 2816 vs 2808 over 19 tracks). The totals
// must come from the same values as the plan, or every plan shows a diff
// and applying it fails with an inconsistent result.
func TestTotalsDoNotDriftWhenServerDurationsDiffer(t *testing.T) {
	e := setup(t)
	var cardID string
	cfg := e.cardConfig("Totals", false, false)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: cfg,
				Check: func(s *terraform.State) error {
					cardID = s.RootModule().Resources["yoto_card.bedtime"].Primary.ID
					e.fake.Mutate(cardID, func(c map[string]any) {
						for _, ch := range c["content"].(map[string]any)["chapters"].([]any) {
							for _, tr := range ch.(map[string]any)["tracks"].([]any) {
								m := tr.(map[string]any)
								m["duration"] = m["duration"].(float64) + 0.6
								m["fileSize"] = m["fileSize"].(float64) + 7
							}
						}
					})
					return nil
				},
			},
			{Config: cfg, PlanOnly: true}, // no diff
			{
				// Only allow_delete changes: must apply cleanly.
				Config: e.cardConfig("Totals", false, true),
				Check: resource.TestCheckResourceAttr("yoto_card.bedtime", "total_file_size",
					fmt.Sprint(2*(len("story one audio")+len("story two audio, longer")))),
			},
		},
	})
}

// Reordering chapters in Terraform moves app-made chapter settings with the
// chapter, not with the position.
func TestReorderKeepsAppChapterSettings(t *testing.T) {
	e := setup(t)
	cfg := func(order ...string) string {
		chs := map[string]string{
			"one": `{ title = "One", tracks = [{ title = "One", audio = yoto_audio.story1 }] },`,
			"two": `{ title = "Two", tracks = [{ title = "Two", audio = yoto_audio.story2 }] },`,
		}
		body := ""
		for _, o := range order {
			body += chs[o] + "\n"
		}
		return fmt.Sprintf(`
resource "yoto_audio" "story1" { file = "%[1]s/story1.mp3" }
resource "yoto_audio" "story2" { file = "%[1]s/story2.mp3" }
resource "yoto_card" "c" {
  title    = "Reorder"
  chapters = [
%[2]s  ]
}
`, e.dir, body)
	}
	var cardID string
	ambientOf := func(title string) any {
		for _, x := range e.fake.Card(cardID)["content"].(map[string]any)["chapters"].([]any) {
			if ch := x.(map[string]any); ch["title"] == title {
				return ch["ambient"]
			}
		}
		return nil
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: cfg("one", "two"),
				Check: func(s *terraform.State) error {
					cardID = s.RootModule().Resources["yoto_card.c"].Primary.ID
					// Set in the app: an ambient colour on chapter "Two".
					e.fake.Mutate(cardID, func(c map[string]any) {
						ch := c["content"].(map[string]any)["chapters"].([]any)[1].(map[string]any)
						ch["ambient"] = map[string]any{"defaultTrackAmbient": "green"}
					})
					return nil
				},
			},
			{
				Config: cfg("two", "one"),
				Check: func(*terraform.State) error {
					if ambientOf("Two") == nil || ambientOf("One") != nil {
						return fmt.Errorf("ambient did not follow the chapter: Two=%v One=%v", ambientOf("Two"), ambientOf("One"))
					}
					ch0 := e.fake.Card(cardID)["content"].(map[string]any)["chapters"].([]any)[0].(map[string]any)
					if ch0["key"] != "01" || ch0["overlayLabel"] != "1" {
						return fmt.Errorf("first chapter key/label = %v/%v", ch0["key"], ch0["overlayLabel"])
					}
					return nil
				},
			},
			{Config: cfg("two", "one"), PlanOnly: true},
		},
	})
}
