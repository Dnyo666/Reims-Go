package guesttools

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestGuestAgentClipboardScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		candidates := []string{"C:/Program Files/Git/bin/sh.exe"}
		if gitExe, lookErr := exec.LookPath("git"); lookErr == nil {
			gitRoot := filepath.Dir(filepath.Dir(gitExe))
			candidates = append(candidates, filepath.ToSlash(filepath.Join(gitRoot, "bin", "sh.exe")))
		}
		for _, cand := range candidates {
			if _, statErr := os.Stat(cand); statErr == nil {
				sh, err = cand, nil
				break
			}
		}
		if err != nil {
			t.Skip("POSIX sh is unavailable")
		}
	}
	agent := string(GuestAgentScript())
	start := strings.Index(agent, "read_local_clipboard() {")
	end := strings.Index(agent, "sync_files() {")
	if start < 0 || end <= start {
		t.Fatal("missing generated clipboard code")
	}
	if !regexp.MustCompile(`agent_version\\":([6-9]|[1-9][0-9]+)[,\}]`).MatchString(agent) {
		t.Fatal("clipboard sync requires agent version 6 or newer")
	}
	if !strings.Contains(agent[start:end], `-H "Content-Type: $ct" ${1+"$@"}`) {
		t.Fatal("POST must guard empty positional arguments under Bash 3.2 set -u")
	}
	clipSection := agent[start:end]
	for _, bad := range []string{
		"$.NSMutableArray.array()",
		"$.NSMutableArray.alloc.init",
		"EncodingError(mfPath, $.NSUTF8StringEncoding, null)",
		"EncodingError(outPath, true, $.NSUTF8StringEncoding, null)",
		"attributesOfItemAtPathError(p, null)",
	} {
		if strings.Contains(clipSection, bad) {
			t.Fatalf("guest JXA clipboard code contains broken ObjC bridge pattern: %s", bad)
		}
	}
	for _, must := range []string{
		"$.NSMutableArray.arrayWithCapacity(",
		"pb.clearContents",
		`rawURL.indexOf("file:///.file/") === 0`,
		`attrs.objectForKey("NSFileType")`,
	} {
		if !strings.Contains(clipSection, must) {
			t.Fatalf("guest JXA clipboard code missing required ObjC bridge pattern: %s", must)
		}
	}

	for _, name := range []string{
		"failed_png", "failed_text", "reencoded_png", "guest_changes_during_get",
		"conflict", "conflict_skipped_host", "oversized", "disabled_upload", "post_error",
		"guest_only_after_switch", "cold_guest_only", "cold_304", "empty_text_and_png_fallback",
		"files_guest_to_host", "files_host_to_guest_webdav", "files_host_to_guest_webdav_remount",
		"files_host_to_guest_tar_fallback", "files_oversized_local",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lockShellFixture(t)
			tmp := t.TempDir()
			script := filepath.Join(tmp, "clipboard-test.sh")
			code := "set -eu\n" + agent[start:end] + clipboardShellFixture
			if err := os.WriteFile(script, []byte(code), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(sh, script, name)
			cmd.Dir = tmp
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("clipboard script: %v\n%s", err, out)
			}
		})
	}
}

const clipboardShellFixture = `
PATH="/usr/bin:/bin:$PATH"
TMP_DIR=.
INJECT_LOCK=./injecting
REIMS_HOST_URL=http://stub
REIMS_TOKEN=token
printf A > local_value
: > calls
local_info="Unicode text"
flags=""
get_code=200
get_hash=B
get_seq=8
get_kind=text
get_value=B
post_code=200
post_hash=C
post_seq=9
check_post_base=0

hash_file() { cat "$1"; }
hash_png_file() { printf 'png:'; cat "$1"; }
hash_files_manifest() { printf 'files-local:'; tr '\n\t' '__' < "$1"; }
urlencode() { printf '%s' "$1"; }
pbpaste() { cat local_value; }
pbcopy() {
    [ "$flags" != fail ] || return 1
    cat > local_value
}
osascript() {
    if [ "$1" = "-l" ] && [ "$2" = "JavaScript" ]; then
        case "$4" in
            '/* reims-read-files */'*)
                if [ -f local_files_manifest ]; then
                    cp local_files_manifest "$REIMS_CLIP_OUT_FILE"
                    cat local_files_mode
                fi
                ;;
            '/* reims-write-files */'*)
                [ "$flags" != fail ] || { printf 'err\n'; return 0; }
                item_name=$(sed -n 's/.*"items"[[:space:]]*:[[:space:]]*\["\([^"]*\)".*/\1/p' "$REIMS_CLIP_MANIFEST_FILE")
                target_file="${REIMS_CLIP_BATCH_DIR%/}/$item_name"
                [ -e "$target_file" ] || { printf 'err\n'; return 0; }
                printf 'hosted\t%s\n' "$target_file" > local_files_manifest
                printf 'files_hosted\n' > local_files_mode
                local_info="«class furl», Unicode text"
                printf '%s\n' "$target_file" > written_clip_path
                printf 'ok\n'
                ;;
        esac
        return 0
    fi
    case "$2" in
        'clipboard info')
            if [ -f reencoded ]; then
                printf 'PNGf\n'
            else
                printf '%s\n' "$local_info"
            fi
            ;;
        'set fp to open for access'*)
            case "$6" in
                *PNGf*)
                    [ -f reencoded ] || return 1
                    cat local_value > ./clip_in
                    ;;
                *TIFF*) printf 'tiff' > ./clip_in.tiff ;;
            esac
            ;;
        'set the clipboard'*)
            [ "$flags" != fail ] || return 1
            printf 'B-reencoded' > local_value
            : > reencoded
            ;;
    esac
}
sips() { printf 'tiff-converted' > "$6"; }
curl() {
    method=GET
    headers=""
    output=""
    base=""
    ctype=""
    body=""
    url=""
    while [ "$#" -gt 0 ]; do
        case "$1" in
            -X) method="$2"; shift ;;
            -D) headers="$2"; shift ;;
            -o) output="$2"; shift ;;
            --data-binary) body="${2#@}"; shift ;;
            -H)
                case "$2" in
                    'X-Clip-Base-Seq: '*) base="$2" ;;
                    'Content-Type: '*) ctype="${2#Content-Type: }" ;;
                esac
                shift
                ;;
            http://*) url="$1" ;;
        esac
        shift
    done
    if [ "$method" = POST ]; then
        printf '%s %s\n' "$method" "$base" >> calls
        printf '%s\n' "$ctype" > last_post_ctype
        if [ "$check_post_base" = 1 ] && [ "$get_code" != 204 ] && [ "$base" != "X-Clip-Base-Seq: $get_seq" ]; then
            printf 'X-Clip-Seq: %s\r\n' "$get_seq" > "$headers"
            printf '409'
            return
        fi
        if [ "$post_code" = 200 ]; then
            cat "$body" > host_value
        fi
        printf 'X-Clip-Hash: %s\r\nX-Clip-Seq: %s\r\n' "$post_hash" "$post_seq" > "$headers"
        printf '%s' "$post_code"
    else
        printf '%s %s\n' "$method" "$url" >> calls
        case "$url" in
            *'format=tar'*)
                if [ "${tar_dl_code:-200}" = "200" ] && [ -f host_tar_payload ]; then
                    cp host_tar_payload "$output"
                fi
                printf '%s' "${tar_dl_code:-200}"
                return
                ;;
        esac
        printf 'X-Clip-Hash: %s\r\nX-Clip-Seq: %s\r\nX-Clip-Kind: %s\r\n' "$get_hash" "$get_seq" "$get_kind" > "$headers"
        printf '%s' "$get_value" > "$output"
        if [ "$flags" = guest_change ]; then
            printf C > local_value
        fi
        printf '%s' "$get_code"
    fi
}
expect() {
    if [ "$1" != "$2" ]; then
        printf 'expected <%s>, got <%s>\n' "$2" "$1" >&2
        cat calls >&2
        exit 1
    fi
}
methods() { awk '{print $1}' calls | paste -sd ',' -; }

case "$1" in
    failed_png|failed_text)
        [ "$1" != failed_png ] || get_kind=png
        last_local_hash=A
        last_server_hash=A
        last_server_seq=7
        flags=fail
        sync_clipboard
        sync_clipboard
        expect "$(methods)" GET,GET
        expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat local_value)" A/A/7/A
        ;;
    reencoded_png)
        get_kind=png
        get_hash=png:B
        sync_clipboard
        expect "$last_local_hash/$last_server_hash/$last_server_seq" png:B-reencoded/png:B/8
        get_code=304
        sync_clipboard
        expect "$(methods)" GET,GET
        grep -F 'since=png:B&' calls
        ;;
    guest_changes_during_get)
        last_local_hash=A
        last_server_hash=A
        last_server_seq=7
        flags=guest_change
        check_post_base=1
        sync_clipboard
        expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat local_value)" A/A/8/C
        flags=""
        sync_clipboard
        expect "$(methods)" GET,POST
        grep -Fx 'POST X-Clip-Base-Seq: 8' calls
        expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat local_value)/$(cat host_value)" C/C/9/C/C
        ;;
    conflict|conflict_skipped_host|oversized|disabled_upload|post_error)
        last_local_hash=old
        last_server_hash=old-remote
        last_server_seq=7
        case "$1" in
            conflict) post_code=409 ;;
            conflict_skipped_host)
                get_code=304
                get_hash=""
                check_post_base=1
                printf host-image > host_value
                ;;
            oversized) post_code=413 ;;
            disabled_upload) post_code=204; get_code=304; get_hash=old-remote; get_seq=7 ;;
            post_error) post_code=500 ;;
        esac
        sync_clipboard
        expect "$(methods)" POST,GET
        grep -Fx 'POST X-Clip-Base-Seq: 7' calls
        grep -F 'since=old-remote&' calls
        case "$1" in
            conflict_skipped_host)
                expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat local_value)" A/old-remote/8/A
                sync_clipboard
                expect "$(methods)" POST,GET,GET
                expect "$(cat host_value)" host-image
                printf C > local_value
                sync_clipboard
                expect "$(methods)" POST,GET,GET,POST
                grep -Fx 'POST X-Clip-Base-Seq: 8' calls
                expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat host_value)" C/C/9/C
                ;;
            disabled_upload)
                expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat local_value)" A/old-remote/7/A
                ;;
            *)
                expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat local_value)" B/B/8/B
                ;;
        esac
        if [ "$1" = oversized ]; then
            get_code=304
            sync_clipboard
            expect "$(methods)" POST,GET,GET
        fi
        ;;
    guest_only_after_switch)
        sync_clipboard
        expect "$last_local_hash/$last_server_hash/$last_server_seq" B/B/8
        check_post_base=1
        get_code=204
        get_seq=9
        post_seq=10
        printf 'new host' > host_value
        printf C > local_value
        sync_clipboard
        expect "$(methods)" GET,POST
        grep -Fx 'POST X-Clip-Base-Seq: 8' calls
        expect "$(cat host_value)" C
        sync_clipboard
        expect "$(methods)" GET,POST,GET
        expect "$last_local_hash/$last_server_hash/$last_server_seq" C/C/
        ;;
    cold_guest_only|cold_304)
        get_code=204
        expected_base="POST "
        if [ "$1" = cold_304 ]; then
            get_code=304
            get_hash=""
            expected_base="POST X-Clip-Base-Seq: 8"
        fi
        sync_clipboard
        expect "$last_local_hash/$last_server_hash" A/
        printf C > local_value
        sync_clipboard
        expect "$(methods)" GET,POST
        grep -Fx "$expected_base" calls
        expect "$last_local_hash/$last_server_hash/$last_server_seq" C/C/9
        if [ "$1" = cold_guest_only ]; then
            check_post_base=1
            get_seq=10
            post_seq=11
            post_hash=D
            printf 'new host' > host_value
            printf D > local_value
            sync_clipboard
            expect "$(methods)" GET,POST,POST
            grep -Fx 'POST X-Clip-Base-Seq: 9' calls
            expect "$last_local_hash/$last_server_hash/$last_server_seq/$(cat host_value)" D/D/11/D
        fi
        ;;
    empty_text_and_png_fallback)
        local_info="Unicode text, PNGf, TIFF"
        : > local_value
        expect "$(read_local_clipboard ./clip_in)" png
        expect "$(cat ./clip_in)" tiff-converted
        ;;
    files_guest_to_host)
        last_local_hash=init
        last_server_hash=init-srv
        last_server_seq=3
        post_hash=files-srv-hash
        post_seq=4
        mkdir -p src_dir
        printf 'hello-from-finder' > src_dir/report.txt
        # Finder puts both furl and plain filename text on pasteboard; furl must win.
        printf 'report.txt' > local_value
        local_info="«class furl», Unicode text"
        printf 'f\t17\t1700000000\t%s/src_dir/report.txt\n' "$PWD" > local_files_manifest
        printf 'files\n' > local_files_mode
        sync_clipboard
        expect "$(methods)" POST
        expect "$(cat last_post_ctype)" "application/x-tar"
        mkdir -p unpacked_post
        tar -xf host_value -C unpacked_post
        expect "$(cat unpacked_post/report.txt)" "hello-from-finder"
        expect "$last_server_hash/$last_server_seq" "files-srv-hash/4"
        # Next poll must send accept=image,files and not re-POST unchanged local files.
        get_code=304
        get_hash=files-srv-hash
        get_seq=4
        sync_clipboard
        expect "$(methods)" POST,GET
        grep -F 'accept=image,files' calls
        ;;
    files_host_to_guest_webdav)
        REIMS_VM=mac
        CLIP_MOUNT="$PWD/clip_mount"
        mount_calls=0
        ensure_clip_mount() {
            mount_calls=$((mount_calls + 1))
            mkdir -p "$CLIP_MOUNT/b_host1"
            printf 'zero-copy-payload' > "$CLIP_MOUNT/b_host1/movie.mp4"
            return 0
        }
        get_kind=files
        get_hash=host-batch-1
        get_seq=11
        get_value='{"batch":"b_host1","items":["movie.mp4"],"total_bytes":999999999,"exceeds_tar_limit":true}'
        sync_clipboard
        expect "$mount_calls" 1
        expect "$(cat written_clip_path)" "$CLIP_MOUNT/b_host1/movie.mp4"
        expect "$last_server_hash/$last_server_seq" "host-batch-1/11"
        # Hosted clip_mount paths must NEVER echo back as a guest->host POST!
        get_code=304
        sync_clipboard
        expect "$(methods)" GET,GET
        ;;
    files_host_to_guest_webdav_remount)
        REIMS_VM=mac
        CLIP_MOUNT="$PWD/clip_mount"
        mkdir -p "$CLIP_MOUNT"
        mount_calls=0
        unmount_calls=0
        unmount_shared_folder() {
            unmount_calls=$((unmount_calls + 1))
            return 0
        }
        ensure_clip_mount() {
            mount_calls=$((mount_calls + 1))
            if [ "$unmount_calls" -ge 1 ]; then
                mkdir -p "$CLIP_MOUNT/b_fresh"
                printf 'remounted-payload' > "$CLIP_MOUNT/b_fresh/doc.docx"
            fi
            return 0
        }
        get_kind=files
        get_hash=host-batch-fresh
        get_seq=21
        get_value='{"batch":"b_fresh","items":["doc.docx"],"total_bytes":17,"exceeds_tar_limit":false}'
        sync_clipboard
        expect "$unmount_calls" 1
        expect "$mount_calls" 2
        expect "$(cat written_clip_path)" "$CLIP_MOUNT/b_fresh/doc.docx"
        expect "$last_server_hash/$last_server_seq" "host-batch-fresh/21"
        ;;
    files_host_to_guest_tar_fallback)
        REIMS_VM=mac
        CLIP_MOUNT="$PWD/clip_mount"
        CLIP_FALLBACK_DIR="$PWD/clip_files"
        ensure_clip_mount() { return 1; }
        mkdir -p host_src
        printf 'tar-fallback-data' > host_src/small.txt
        tar -cf host_tar_payload -C host_src ./small.txt
        get_kind=files
        get_hash=host-batch-small
        get_seq=12
        get_value='{"batch":"b_small","items":["small.txt"],"total_bytes":17,"exceeds_tar_limit":false}'
        sync_clipboard
        expect "$(cat written_clip_path)" "$CLIP_FALLBACK_DIR/b_small/small.txt"
        expect "$(cat "$CLIP_FALLBACK_DIR/b_small/small.txt")" "tar-fallback-data"
        # Oversized batch when WebDAV is down skips cleanly and records hash to avoid tight loops.
        get_hash=host-batch-huge
        get_seq=13
        get_value='{"batch":"b_huge","items":["huge.iso"],"total_bytes":999999999,"exceeds_tar_limit":true}'
        sync_clipboard
        expect "$last_server_hash/$last_server_seq" "host-batch-huge/13"
        ;;
    files_oversized_local)
        last_local_hash=old
        last_server_hash=old-srv
        last_server_seq=5
        clip_max_file_bytes=10
        mkdir -p big_src
        printf '0123456789ABCDEF' > big_src/big.bin
        local_info="«class furl», Unicode text"
        printf 'f\t16\t1700000000\t%s/big_src/big.bin\n' "$PWD" > local_files_manifest
        printf 'files\n' > local_files_mode
        get_code=304
        get_hash=old-srv
        get_seq=5
        sync_clipboard
        # Must skip POST (neither tar nor fallback filename text) and advance last_local_hash.
        expect "$(methods)" GET
        sync_clipboard
        expect "$(methods)" GET,GET
        ;;
esac
`
