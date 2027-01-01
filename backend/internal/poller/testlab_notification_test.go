package poller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"capacitarr/internal/db"
	"capacitarr/internal/notifications"
	"capacitarr/internal/services"
	"capacitarr/internal/services/settings"
	"capacitarr/internal/testlab"
)

// These tests cover what the summary of a real run says (#197, #220), and who gets it (#219).

// summaries receives what Capacitarr sends to Discord and Apprise.
type summaries chan string

func receiveSummaries(t *testing.T, reg *services.Registry) summaries {
	t.Helper()
	return receiveSummariesAt(t, reg, "verbose")
}

// receiveSummariesAt is receiveSummaries for channels at another level.
func receiveSummariesAt(t *testing.T, reg *services.Registry, level string) summaries {
	t.Helper()
	received := make(summaries, 10)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var msg struct {
			Body   string // Apprise
			Embeds []struct{ Title, Description string }
		}
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Errorf("read the summary: %v", err)
		}
		for _, e := range msg.Embeds {
			msg.Body += e.Title + "\n" + strings.ReplaceAll(e.Description, "**", "")
		}
		received <- msg.Body
	}))
	t.Cleanup(server.Close)
	for _, kind := range []string{"discord", "apprise"} {
		if _, err := reg.NotificationChannel.Create(db.NotificationConfig{
			Type: kind, Name: kind, WebhookURL: server.URL, Enabled: true, NotificationLevel: level,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return received
}

// want checks the summaries of one run: every text must be in both.
func (s summaries) want(t *testing.T, texts ...string) {
	t.Helper()
	for range 2 {
		got := s.next(t)
		for _, text := range texts {
			if !strings.Contains(got, text) {
				t.Errorf("the summary does not say %q:\n%s", text, got)
			}
		}
	}
}

func (s summaries) next(t *testing.T) string {
	t.Helper()
	select {
	case got := <-s:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("no summary was sent")
		return ""
	}
}

// The disk is 90% full, and its target is 75%.
func TestLab_SummaryOfARun(t *testing.T) {
	for mode, want := range map[string][]string{
		db.ModeAuto:     {"🧹 Cleanup Started\n", "Sent 3 items for deletion (180.0 GB)\n", "90% → 75%"},
		db.ModeApproval: {"📋 Items Queued for Approval\n", "3 items need your approval (180.0 GB)\n", "90% / 85%"},
		db.ModeDryRun:   {"🔍 Dry-Run Complete\n", "3 candidates, would free 180.0 GB\n", "90% / 85%"},
	} {
		t.Run(mode, func(t *testing.T) {
			p, reg, _ := setupLab(t, "shared-disk", mode)
			received := receiveSummaries(t, reg)
			p.poll()
			received.want(t, want...)

			if mode == db.ModeAuto {
				settle(t, reg)
				p.poll()
				received.want(t, "✅ All Clear\n", " items — all within threshold\n", "72% / 85%")
			}
		})
	}
}

func TestLab_SummaryOfASunsetRun(t *testing.T) {
	for name, tt := range map[string]struct {
		critical, target, start float64 // In percent. The disk is 90% full
		score                   float64 // Of the expired movie, when its countdown started
		want                    []string
	}{
		"countdown is over": {99, 97, 95, 0.01, []string{"🧹 Cleanup Started\n", "☀️ 1 item sent for deletion (50.0 GB)\n"}},
		"saved":             {99, 97, 95, 1000, []string{"✅ All Clear\n", "☀️ 1 item saved\n"}},
		"new items":         {99, 87, 85, 1000, []string{"☀️ Items Entered Sunset\n", "1 item entered sunset · 1 item saved\n"}},
		"above critical":    {88, 82, 80, 0.01, []string{"🧹 Cleanup Started\n", "entered sunset · 2 items sent for deletion (100.0 GB)\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			p, reg, _ := setupLab(t, "shared-disk", db.ModeDryRun)
			group := onlyDiskGroup(t, p, reg)
			waitForEmptyQueue(t, reg)
			if _, err := reg.DiskGroup.UpdateThresholds(group.ID, tt.critical, tt.target, nil, db.ModeSunset, &tt.start); err != nil {
				t.Fatal(err)
			}
			holdExpiredMovie(t, reg, group.ID, tt.score)
			received := receiveSummaries(t, reg)
			p.poll()
			received.want(t, tt.want...)
		})
	}
}

// With deletions turned off, auto and sunset mode only simulate them.
func TestLab_SummaryWithDeletionsTurnedOff(t *testing.T) {
	for mode, title := range map[string]string{db.ModeAuto: "🔍 Dry-Run Complete\n", db.ModeSunset: "☀️ Items Entered Sunset\n"} {
		t.Run(mode, func(t *testing.T) {
			p, reg, lab := setupLab(t, "shared-disk", mode)
			if mode == db.ModeSunset {
				holdExpiredMovie(t, reg, setUpSunset(t, p, reg).ID, 0.01)
			}
			off := false
			if _, err := reg.Settings.PatchEnginePreferences(settings.EnginePreferencePatch{DeletionsEnabled: &off}); err != nil {
				t.Fatal(err)
			}
			received := receiveSummaries(t, reg)
			p.poll()
			received.want(t, title, "simulated the deletion of ", ", because deletions are turned off\n", "90% / ")

			waitForEmptyQueue(t, reg)
			if got := lab.Requests(testlab.Changes); len(got) != 0 {
				t.Errorf("deleted %+v", got)
			}
		})
	}
}

// The disk is 90% full, but a run must not clean it up.
func TestLab_SummaryOfAPausedDisk(t *testing.T) {
	type setup func(t *testing.T, mode string) (*Poller, *services.Registry)
	lab := func(scenario string) setup {
		return func(t *testing.T, mode string) (*Poller, *services.Registry) {
			p, reg, _ := setupLab(t, scenario, mode)
			return p, reg
		}
	}
	for name, tt := range map[string]struct {
		setup setup
		mode  string
		want  string
	}{
		"recycle bin, auto":     {lab("recycle-bin"), db.ModeAuto, "🧹 Cleanup is paused, because the recycle bin is on in radarr\n"},
		"recycle bin, approval": {lab("recycle-bin"), db.ModeApproval, "📋 Cleanup is paused, because the recycle bin is on in radarr\n"},
		"recycle bin, sunset":   {lab("recycle-bin"), db.ModeSunset, "☀️ Cleanup is paused, because the recycle bin is on in radarr\n"},
		"unknown disks":         {lab("different-disks"), db.ModeAuto, "Cleanup is paused, because it is unclear which disk each app uses\n"},
		"missing data": {func(t *testing.T, mode string) (*Poller, *services.Registry) {
			p, reg, _ := setupLab(t, "shared-disk", mode)
			keepRequestedMovies(t, reg).offline = true
			return p, reg
		}, db.ModeAuto, "Cleanup is paused, because data that protects media is missing: requests from "},
		"stuck deletion": {func(t *testing.T, mode string) (*Poller, *services.Registry) {
			p, reg, _, _ := stuckLab(t, mode)
			return p, reg
		}, db.ModeAuto, "Cleanup is paused, because it is unclear whether the files of \""},
	} {
		t.Run(name, func(t *testing.T) {
			p, reg := tt.setup(t, tt.mode)
			received := receiveSummaries(t, reg)
			p.poll()
			received.want(t, "⚠️ Cleanup Paused\n", tt.want, "90% / 85%")
		})
	}
}

func TestLab_SummaryWithoutASunsetThreshold(t *testing.T) {
	p, reg, _ := setupLab(t, "shared-disk", db.ModeSunset)
	received := receiveSummaries(t, reg)
	p.poll()
	received.want(t, "⚠️ Cleanup Failed\n", "☀️ Cleanup failed because no sunset threshold is set\n", "90% / 85%")
}

// The countdown already has enough items to get the disk below its limit.
func TestLab_SummaryWhileTheCountdownRuns(t *testing.T) {
	p, reg, _ := setupLab(t, "shared-disk", db.ModeDryRun)
	group := onlyDiskGroup(t, p, reg)
	waitForEmptyQueue(t, reg)
	start := 85.0
	if _, err := reg.DiskGroup.UpdateThresholds(group.ID, 99, 87, nil, db.ModeSunset, &start); err != nil {
		t.Fatal(err)
	}
	received := receiveSummaries(t, reg)
	p.poll()
	received.want(t, "☀️ Items Entered Sunset\n", " entered sunset\n")
	p.poll()
	received.want(t, "✅ All Clear\n", " items — enough is already on the countdown\n", "90% / 99%")
}

// Channels at the default level get the summary of every run, but without the disk in
// dry-run mode.
func TestLab_SummaryWithOneDiskInDryRunMode(t *testing.T) {
	disk := func(path string) testlab.Storage {
		return testlab.Storage{Mounts: []testlab.Mount{{Path: path, Disk: testlab.NewDisk(100*testlab.GB, 50*testlab.GB)}}}
	}
	for _, dryRun := range []string{"/movies", "/tv"} {
		t.Run(dryRun, func(t *testing.T) {
			p, reg := connectLab(t, testlab.New(
				testlab.Entry{Name: "radarr", Service: testlab.NewRadarr(disk("/movies"),
					testlab.Movie{Title: "Serenity", Year: 2005, Size: 40 * testlab.GB})},
				testlab.Entry{Name: "sonarr", Service: testlab.NewSonarr(disk("/tv"), testlab.Show{
					Title: "Firefly", Year: 2002, Seasons: []testlab.Season{{Number: 1, Episodes: 4, EpisodeSize: 10 * testlab.GB}},
				})},
			), db.ModeApproval)
			p.poll()
			groups, err := reg.DiskGroup.List()
			if err != nil || len(groups) != 2 {
				t.Fatalf("disk groups = %+v (error %v), want 2", groups, err)
			}
			for _, g := range groups {
				if g.MountPath != dryRun {
					continue
				}
				if _, err := reg.DiskGroup.UpdateThresholds(g.ID, g.ThresholdPct, g.TargetPct, nil, db.ModeDryRun, nil); err != nil {
					t.Fatal(err)
				}
			}

			received := receiveSummariesAt(t, reg, "normal")
			for range 5 {
				// Otherwise, the run is skipped and sends no summary.
				waitForEmptyQueue(t, reg)
				p.poll()
				for range 2 {
					got := received.next(t)
					if !strings.Contains(got, "1 item needs your approval (40.0 GB)\n") || strings.Contains(got, dryRun) {
						t.Errorf("want only the disk in approval mode, got:\n%s", got)
					}
				}
			}
		})
	}
}

// The disks are in a map, which Go reads in a random order.
func TestDigestGroups_SameOrderInEveryRun(t *testing.T) {
	for range 20 {
		acc := NewRunAccumulator()
		for id := uint(5); id > 0; id-- {
			acc.GetOrCreate(id, fmt.Sprintf("/disk%d", id), db.ModeAuto)
		}
		groups := digestGroups(acc)
		if !slices.IsSortedFunc(groups, func(a, b notifications.GroupDigest) int {
			return strings.Compare(a.MountPath, b.MountPath)
		}) || len(groups) != 5 {
			t.Fatalf("want disk 1 to 5, got %+v", groups)
		}
	}
}
