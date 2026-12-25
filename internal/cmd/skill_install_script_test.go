package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestInstallScript_Skill runs install.sh against a fake release: curl is a
// script that serves files from a folder, and the released binary is a script
// that logs its arguments. Nothing is downloaded.
func TestInstallScript_Skill(t *testing.T) {
	if runtime.GOOS == goosWindows {
		t.Skip("install.sh is for macOS and Linux")
	}
	const (
		withSkill    = "#!/bin/sh\necho \"$@\" >> \"$OPENALGO_TEST_LOG\"\necho \"ran $*\"\n"
		withoutSkill = "#!/bin/sh\necho 'unknown command \"skill\"' >&2\nexit 1\n"
		failingSkill = "#!/bin/sh\necho \"$@\" >> \"$OPENALGO_TEST_LOG\"\n[ \"$2\" = --help ] && exit 0\necho 'disk full' >&2\nexit 1\n"
	)
	cases := []struct {
		name, binary string
		env          []string
		root         bool
		ran          bool   // `skill install` was run
		says         string // expected in the output
		quiet        bool   // nothing about the skill in the output
	}{
		{name: "installs the skill", binary: withSkill, ran: true, says: "ran skill install"},
		{name: "OPENALGO_NO_SKILL=1", binary: withSkill, env: []string{"OPENALGO_NO_SKILL=1"}, quiet: true},
		{name: "older release", binary: withoutSkill, quiet: true},
		{name: "a failure is a note", binary: failingSkill, ran: true, says: "Note: the skill for coding agents was not installed"},
		// Under sudo the home folder may be root's, or the user's with files
		// the user can then no longer change.
		{name: "sudo", binary: withSkill, env: []string{"SUDO_USER=u"}, root: true, says: "openalgo skill install"},
		{name: "plain root", binary: withSkill, root: true, ran: true, says: "ran skill install"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			release, bin, home, dir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
			log := filepath.Join(home, "log")
			script := func(path, text string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			script(filepath.Join(release, "openalgo"), c.binary)
			script(filepath.Join(bin, "curl"), "#!/bin/sh\n# curl -fsSL -o FILE URL\ncp \"$OPENALGO_TEST_RELEASE/${4##*/}\" \"$3\"\n")
			if c.root {
				script(filepath.Join(bin, "id"), "#!/bin/sh\necho 0\n")
			}
			pack := exec.Command("sh", "-c", `set -e
cd "$1"
os=$(uname -s | tr '[:upper:]' '[:lower:]')
for arch in amd64 arm64; do tar -czf "openalgo-cli_9.9.9_${os}_$arch.tar.gz" openalgo; done
if command -v sha256sum >/dev/null 2>&1; then sha256sum *.tar.gz; else shasum -a 256 *.tar.gz; fi > checksums.txt`, "sh", release)
			if out, err := pack.CombinedOutput(); err != nil {
				t.Fatalf("packing the fake release: %v\n%s", err, out)
			}

			install := exec.Command("sh", filepath.Join(projectRoot(), "install.sh"))
			install.Env = append([]string{
				"PATH=" + strings.Join([]string{bin, dir, os.Getenv("PATH")}, string(os.PathListSeparator)),
				"HOME=" + home,
				"OPENALGO_CLI_VERSION=v9.9.9",
				"OPENALGO_INSTALL_DIR=" + dir,
				"OPENALGO_TEST_RELEASE=" + release,
				"OPENALGO_TEST_LOG=" + log,
			}, c.env...)
			raw, err := install.CombinedOutput()
			out := string(raw)
			if err != nil {
				t.Fatalf("install failed: %v\n%s", err, out)
			}
			if !exists(filepath.Join(dir, "openalgo")) || !strings.Contains(out, "Next: openalgo profile login") {
				t.Errorf("the install did not finish:\n%s", out)
			}
			calls, _ := os.ReadFile(log)
			if ran := strings.Contains(string(calls), "skill install\n"); ran != c.ran {
				t.Errorf("skill install ran = %v, want %v:\n%s", ran, c.ran, out)
			}
			if !strings.Contains(out, c.says) {
				t.Errorf("output should contain %q:\n%s", c.says, out)
			}
			if c.quiet && (strings.Contains(out, "skill") || strings.Contains(out, "unknown command")) {
				t.Errorf("output should not mention the skill:\n%s", out)
			}
		})
	}
}
