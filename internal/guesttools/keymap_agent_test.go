package guesttools

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGuestAgentKeymapScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		sh = "C:/Program Files/Git/bin/sh.exe"
		if _, err := os.Stat(sh); err != nil {
			t.Skip("POSIX sh is unavailable")
		}
	}
	agent := string(GuestAgentScript())
	start := strings.Index(agent, "apply_hidutil_carrier() {")
	end := strings.Index(agent, "load_conf() {")
	if start < 0 || end <= start || !strings.Contains(agent, `"agent_version\":`+strconv.Itoa(CurrentAgentVersion)+`,\"keymap_active\":$keymap_active`) {
		t.Fatal("missing guest keymap script or current agent version in status")
	}
	t.Run("config_reports_keymap_before_mounts", func(t *testing.T) {
		lockShellFixture(t)
		fixture := keymapShellFixture + strings.ReplaceAll(agent[start:end], "/usr/bin/hidutil", "hidutil") +
			scriptSection(t, agent, "apply_host_config() {", "\nreport_status() {") + `
REIMS_HOST_URL=http://stub
REIMS_TOKEN=token
TMP_DIR=.
curl() { printf '{"keymap_carrier_enabled":%s}' "$enabled"; }
sync_window_reporter() { :; }
sync_timezone() { :; }
report_status() { printf 'status %s\n' "$keymap_active"; }
sync_drive_mounts() { printf 'drives\n'; }
sync_folder_mounts() { printf 'folders\n'; }
enabled=true
apply_host_config
apply_host_config
enabled=false
apply_host_config
`
		cmd := exec.Command(sh, "-s")
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(fixture)
		const want = "status true\ndrives\nfolders\ndrives\nfolders\nstatus false\ndrives\nfolders\n"
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != want {
			t.Fatalf("config order = %q, %v; want %q", out, err, want)
		}
	})
	t.Run("file_sync_worker", func(t *testing.T) {
		lockShellFixture(t)
		cleanup := scriptSection(t, agent, "\ncleanup() {", "\ntrap cleanup EXIT")
		startup := scriptSection(t, agent, "\ntext_input_loop &", "\nwhile :; do")
		_, main, _ := strings.Cut(agent, startup)
		if !strings.Contains(startup, "file_sync_loop &\nFILE_SYNC_PID=$!") ||
			!strings.Contains(cleanup, `kill "$FILE_SYNC_PID"`) || strings.Contains(main, "sync_files") ||
			!strings.Contains(main, `mv -f "$TMP_DIR/mount_mode.tmp" "$TMP_DIR/mount_mode"`) {
			t.Fatal("file sync must run in a background worker with mount mode updates and cleanup")
		}
		fixture := "set -eu\n" + scriptSection(t, agent, "file_sync_loop() {", "\ntext_input_loop &") + `
TMP_DIR=.
polls=0
load_conf() { printf 'config\n'; }
sync_files() { printf 'sync\n'; }
sleep() {
    [ "$1" = 4 ]
    polls=$((polls + 1))
    case "$polls" in
        1) printf 'webdav\n' > mount_mode ;;
        2) printf 'sync\n' > mount_mode ;;
        3) printf 'webdav\n' > mount_mode ;;
        4) exit ;;
    esac
}
file_sync_loop
`
		cmd := exec.Command(sh, "-s")
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(fixture)
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "config\nsync\n" {
			t.Fatalf("worker should sync only in fallback mode: %q, %v", out, err)
		}
	})
	for _, input := range []string{"(null)", "(\n)", "({ HIDKeyboardModifierMappingSrc = 30064771184; HIDKeyboardModifierMappingDst = 30064771299; })"} {
		t.Run(input, func(t *testing.T) {
			t.Parallel()
			lockShellFixture(t)
			dir := t.TempDir()
			fixture := keymapShellFixture + strings.ReplaceAll(agent[start:end], "/usr/bin/hidutil", "hidutil")
			fixture += "\nprintf '%s\\n' \"$1\" > state\nsync_keymap_carrier '{}'\n"
			fixture += "[ \"$keymap_carrier_clean\" = 1 ]\nrm state\nsync_keymap_carrier '{}'\n[ ! -f state ]\n"
			cmd := exec.Command(sh, "-c", fixture, "fixture", input)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("shell fixture: %v\n%s", err, out)
			}
			gets, err := os.ReadFile(filepath.Join(dir, "get.log"))
			if err != nil || strings.TrimSpace(string(gets)) != "get" {
				t.Fatalf("expected exactly one hidutil read: %q, %v", gets, err)
			}
			got, err := os.ReadFile(filepath.Join(dir, "set.log"))
			if strings.Contains(input, "30064771184") {
				if err != nil || strings.TrimSpace(string(got)) != `{"UserKeyMapping":[]}` {
					t.Fatalf("disable output = %q, %v", got, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("empty input should require no write: %q, %v", got, err)
			}
		})
	}
	for _, teardown := range []string{"disable", "exit", "uninstall"} {
		t.Run(teardown, func(t *testing.T) {
			t.Parallel()
			lockShellFixture(t)
			dir := t.TempDir()
			fixture := keymapShellFixture + strings.ReplaceAll(agent[start:end], "/usr/bin/hidutil", "hidutil") + keymapShellExercise
			if teardown == "uninstall" {
				uninstall := string(GuestUninstallScript())
				start := strings.Index(uninstall, "apply_hidutil_carrier() {")
				end := strings.Index(uninstall, "if ! unmount_reims_shares;")
				if start < 0 || end <= start {
					t.Fatal("missing uninstall carrier cleanup")
				}
				fixture += strings.ReplaceAll(uninstall[start:end], "/usr/bin/hidutil", "hidutil")
				fixture += "\ntrap - EXIT\n"
			}
			script := filepath.Join(dir, "keymap.sh")
			if err := os.WriteFile(script, []byte(fixture), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sh, script, teardown)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("shell fixture: %v\n%s", err, out)
			}
			data, err := os.ReadFile(filepath.Join(dir, "set.log"))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) != 2 {
				t.Fatalf("expected one enable and one removal, got %s", data)
			}
			for i, line := range lines {
				var result struct {
					Mappings []struct {
						Src uint64 `json:"HIDKeyboardModifierMappingSrc"`
						Dst uint64 `json:"HIDKeyboardModifierMappingDst"`
					} `json:"UserKeyMapping"`
				}
				if err := json.Unmarshal([]byte(line), &result); err != nil {
					t.Fatal(err)
				}
				want := map[uint64]uint64{0x700000039: 0x7000000E0}
				if i == 0 {
					want[0x70000006F] = 0x7000000E2
					want[0x700000070] = 0x7000000E3
					want[0x700000071] = 0x7000000E7
					want[0x700000073] = 0x7000000E6
				}
				for _, pair := range result.Mappings {
					if want[pair.Src] != pair.Dst || pair.Dst == 0 {
						t.Fatalf("unexpected pair %+v", pair)
					}
					delete(want, pair.Src)
				}
				if len(want) != 0 {
					t.Fatalf("missing mappings: %v", want)
				}
			}
		})
	}
}

const keymapShellFixture = `set -eu
PATH="/usr/bin:/bin:$PATH"
CAFFEINATE_PID=
TEXT_INPUT_PID=
CLIPBOARD_PID=
FILE_SYNC_PID=
INJECT_LOCK=./injecting
keymap_active=false
keymap_applied=false
report_status() { [ "$1" = "1" ] && [ "$keymap_active" = "false" ]; }
hidutil() {
    case "$2" in
        --get) printf "get\n" >> get.log; cat state ;;
        --set)
            printf '%s\n' "$3" >> set.log
            printf '%s\n' "$3" | sed 's/{"UserKeyMapping":\[/(/; s/\]}$/)/; s/"HIDKeyboardModifierMappingSrc":/HIDKeyboardModifierMappingSrc = /g; s/,"HIDKeyboardModifierMappingDst":/; HIDKeyboardModifierMappingDst = /g' > state
            ;;
        *) return 1 ;;
    esac
}
printf '%s\n' '({' 'HIDKeyboardModifierMappingSrc = 0x700000039;' 'HIDKeyboardModifierMappingDst = 0x7000000E0;' '})' > state
`

const keymapShellExercise = `
sync_keymap_carrier '{"keymap_carrier_enabled": true}'
[ "$keymap_active" = "true" ]
sync_keymap_carrier '{"keymap_carrier_enabled":true}'
[ "$keymap_active" = "true" ]
if [ "$1" = "disable" ]; then
    sync_keymap_carrier '{"keymap_carrier_enabled":false}'
    [ "$keymap_active" = "false" ]
fi
`

func TestKeymapCarrierStatusHandshake(t *testing.T) {
	srv := NewTransportServer(nil)
	srv.RegisterVM(VMConfig{VMName: "mac", Token: "token"})
	srv.SetKeymapCarrier("mac", true)
	var statuses []bool
	srv.SetStatusChangeHandler(func(name string) {
		statuses = append(statuses, srv.Status(name, time.Minute).KeymapActive)
	})
	config := httptest.NewRequest("GET", "/v1/config", nil)
	config.Header.Set("Authorization", "Bearer token")
	w := httptest.NewRecorder()
	srv.handleConfig(w, config)
	if !strings.Contains(w.Body.String(), `"keymap_carrier_enabled":true`) {
		t.Fatalf("guest config = %s", w.Body)
	}
	postStatus := func(body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/status", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		srv.handleStatus(w, req)
		if w.Code != 200 {
			t.Fatalf("status = %d: %s", w.Code, w.Body)
		}
	}
	for _, body := range []string{
		`{"agent_version":9,"keymap_active":true}`,
		`{"agent_version":10,"keymap_active":true}`,
		`{"agent_version":10,"keymap_active":true}`,
		`{"agent_version":10,"keymap_active":false}`,
	} {
		postStatus(body)
	}
	if len(statuses) != 3 || statuses[0] || !statuses[1] || statuses[2] {
		t.Fatalf("callbacks = %v", statuses)
	}

	const active = `{"agent_version":10,"keymap_active":true}`
	const inactive = `{"agent_version":10,"keymap_active":false}`
	const maxAge = 30 * time.Second
	check := func(connected, keymapActive bool) {
		t.Helper()
		got := srv.Status("mac", maxAge)
		if got.Connected != connected || got.KeymapActive != keymapActive {
			t.Fatalf("connected/keymap active = %t/%t, want %t/%t", got.Connected, got.KeymapActive, connected, keymapActive)
		}
	}
	postStatus(active)
	vm := srv.vms[normalizeVMRegistryKey("mac")]
	vm.lastStatus = time.Now().Add(-2 * time.Minute)
	srv.touchLastSeen("mac")
	check(true, true)

	vm.lastSeen = vm.lastStatus
	check(false, false)
	statuses = nil
	postStatus(active)
	check(true, true)
	postStatus(inactive)
	check(true, false)
	if len(statuses) != 2 || !statuses[0] || statuses[1] {
		t.Fatalf("callbacks after reconnect and disable = %v", statuses)
	}

	postStatus(active)
	srv.SetKeymapCarrier("mac", false)
	check(true, false)
	srv.SetKeymapCarrier("mac", true)
	check(true, false)
}
