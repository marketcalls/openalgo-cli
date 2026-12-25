package cmd

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	openalgocli "github.com/marketcalls/openalgo-cli"
	"gopkg.in/yaml.v3"
)

// isolateHome points the home folder at a temp folder and empties PATH, so
// no test sees the agents or skills of the machine it runs on.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	return home
}

// runOperational is runRoot for commands that need no API key. It returns
// stderr too.
func runOperational(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	setupTestOutput(t)
	root := Root()
	resetFlags(root)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	defer func() {
		resetFlags(root)
		root.SetOut(nil)
		root.SetErr(nil)
		root.SetArgs(nil)
	}()
	err = root.Execute()
	return out.String(), errOut.String(), err
}

// mustRun runs an operational command that has to succeed.
func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, errOut, err := runOperational(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
	}
	return out
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// hasLine reports whether out has a line made of these words, in order,
// ignoring the column spacing. The last word may be a prefix of the rest.
func hasLine(out string, words ...string) bool {
	want := strings.Join(words, " ")
	for line := range strings.Lines(out) {
		if strings.HasPrefix(strings.Join(strings.Fields(line), " "), want) {
			return true
		}
	}
	return false
}

func claudeSkill(home string) string {
	return filepath.Join(home, ".claude", "skills", "openalgo-cli", "SKILL.md")
}

func sharedSkill(home string) string {
	return filepath.Join(home, ".agents", "skills", "openalgo-cli", "SKILL.md")
}

// installOld puts an earlier version of the skill in place, as an older
// release would have.
func installOld(t *testing.T, file string) {
	t.Helper()
	const old = "an older skill\n"
	mustWrite(t, file, old)
	mustWrite(t, file+".sha256", fmt.Sprintf("%x  SKILL.md\n", sha256.Sum256([]byte(old))))
}

// TestSkillFrontMatter checks the rules agents apply when they load a skill.
func TestSkillFrontMatter(t *testing.T) {
	parts := strings.SplitN(openalgocli.Skill, "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		t.Fatal("SKILL.md must start with front matter between --- lines")
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(parts[1]), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Name != skillName {
		t.Errorf("name = %q, want the folder name %q", meta.Name, skillName)
	}
	if n := len([]rune(meta.Description)); n == 0 || n > 1024 {
		t.Errorf("description has %d characters, want 1 to 1024", n)
	}
}

// TestSkillLocations_AnyOS checks the paths of each OS on every OS.
func TestSkillLocations_AnyOS(t *testing.T) {
	cases := []struct {
		name, goos, home, cwd string
		env                   map[string]string
		want                  []string
	}{
		{
			"unix", "linux", "/home/u", "/work/app", nil,
			[]string{
				"claude user /home/u/.claude/skills/openalgo-cli",
				"codex user /home/u/.agents/skills/openalgo-cli",
				"claude project /work/app/.claude/skills/openalgo-cli",
				"codex project /work/app/.agents/skills/openalgo-cli",
			},
		},
		{
			"windows", goosWindows, `C:\Users\u`, `D:\app`, nil,
			[]string{
				`claude user C:\Users\u\.claude\skills\openalgo-cli`,
				`codex user C:\Users\u\.agents\skills\openalgo-cli`,
				`claude project D:\app\.claude\skills\openalgo-cli`,
				`codex project D:\app\.agents\skills\openalgo-cli`,
			},
		},
		{
			"windows, moved settings folder and drive root", goosWindows, `C:\Users\u`, `D:\`,
			map[string]string{"CLAUDE_CONFIG_DIR": `E:\agents\claude\`},
			[]string{
				`claude user E:\agents\claude\skills\openalgo-cli`,
				`codex user C:\Users\u\.agents\skills\openalgo-cli`,
				`claude project D:\.claude\skills\openalgo-cli`,
				`codex project D:\.agents\skills\openalgo-cli`,
			},
		},
		{
			"container with / as home", "linux", "/", "/",
			map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/"},
			[]string{
				"claude user /cfg/skills/openalgo-cli",
				"codex user /.agents/skills/openalgo-cli",
				"claude project /.claude/skills/openalgo-cli",
				"codex project /.agents/skills/openalgo-cli",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, l := range skillLocations(c.goos, func(k string) string { return c.env[k] }, c.home, c.cwd) {
				got = append(got, l.agent+" "+l.scope+" "+l.dir())
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestSkillInstall_Detects(t *testing.T) {
	t.Run("nothing found", func(t *testing.T) {
		isolateConfig(t)
		home := isolateHome(t)
		out := mustRun(t, "skill", "install")
		if !strings.Contains(out, "--agent all") {
			t.Errorf("output should name --agent all: %q", out)
		}
		if entries, _ := os.ReadDir(home); len(entries) != 0 {
			t.Errorf("home folder should stay empty, has %v", entries)
		}
	})

	t.Run("nothing found, --project", func(t *testing.T) {
		isolateConfig(t)
		isolateHome(t)
		t.Chdir(t.TempDir())
		if out := mustRun(t, "skill", "install", "--project"); !strings.Contains(out, "--agent all --project`") {
			t.Errorf("the suggested command should keep --project: %q", out)
		}
	})

	folders := []struct {
		name          string
		setup         func(t *testing.T, home string)
		claude, codex bool
	}{
		{"claude folder", func(t *testing.T, home string) { mustMkdir(t, filepath.Join(home, ".claude")) }, true, false},
		{"codex folder", func(t *testing.T, home string) { mustMkdir(t, filepath.Join(home, ".codex")) }, false, true},
		{"shared folder", func(t *testing.T, home string) { mustMkdir(t, filepath.Join(home, ".agents")) }, false, true},
		{"moved codex folder", func(t *testing.T, _ string) { t.Setenv("CODEX_HOME", t.TempDir()) }, false, true},
		{"commands on PATH", func(t *testing.T, _ string) {
			bin := t.TempDir()
			for _, name := range []string{"claude", "codex"} {
				if runtime.GOOS == goosWindows {
					name += ".exe"
				}
				if err := os.WriteFile(filepath.Join(bin, name), nil, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", bin)
		}, true, true},
	}
	for _, c := range folders {
		t.Run(c.name, func(t *testing.T) {
			isolateConfig(t)
			home := isolateHome(t)
			c.setup(t, home)
			mustRun(t, "skill", "install")
			if got := exists(claudeSkill(home)); got != c.claude {
				t.Errorf("claude skill written = %v, want %v", got, c.claude)
			}
			if got := exists(sharedSkill(home)); got != c.codex {
				t.Errorf("codex skill written = %v, want %v", got, c.codex)
			}
		})
	}
}

func TestSkillInstall_AgentFlag(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	if _, _, err := runOperational(t, "skill", "install", "--agent", "other"); err == nil || !strings.Contains(err.Error(), "claude, codex or all") {
		t.Errorf("err = %v, want the allowed values", err)
	}
	mustRun(t, "skill", "install", "--agent", "codex")
	if exists(claudeSkill(home)) || !exists(sharedSkill(home)) {
		t.Error("--agent codex should write only the shared folder")
	}
	mustRun(t, "skill", "install", "--agent", "all")
	if readFile(t, claudeSkill(home)) != openalgocli.Skill {
		t.Error("--agent all should write the embedded skill for claude")
	}
}

func TestSkillInstall_ClaudeConfigDir(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	moved := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", moved)
	mustRun(t, "skill", "install")
	if !exists(filepath.Join(moved, "skills", "openalgo-cli", "SKILL.md")) || exists(filepath.Join(home, ".claude")) {
		t.Error("the skill should be under CLAUDE_CONFIG_DIR only")
	}
}

func TestSkillInstall_Project(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	project := t.TempDir()
	t.Chdir(project)
	mustRun(t, "skill", "install", "--agent", "all", "--project")
	if !exists(claudeSkill(project)) || !exists(sharedSkill(project)) {
		t.Error("--project should write to the current folder")
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("home folder should stay empty, has %v", entries)
	}
	mustRun(t, "skill", "uninstall")
	if !exists(claudeSkill(project)) {
		t.Error("uninstall without --project should leave the project copy")
	}
	mustRun(t, "skill", "uninstall", "--project")
	if exists(claudeSkill(project)) || exists(sharedSkill(project)) {
		t.Error("uninstall --project should remove the project copies")
	}
}

func TestSkillInstall_FilesAndModes(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	mustRun(t, "skill", "install", "--agent", "claude")
	file := claudeSkill(home)
	want := fmt.Sprintf("%x  SKILL.md\n", sha256.Sum256([]byte(openalgocli.Skill)))
	if got := readFile(t, file+".sha256"); got != want {
		t.Errorf("record = %q, want %q", got, want)
	}
	entries, err := os.ReadDir(filepath.Dir(file))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("expected only the skill and its record, got %v", entries)
	}
	if runtime.GOOS == goosWindows {
		return
	}
	for path, mode := range map[string]os.FileMode{filepath.Dir(file): 0o755, file: 0o644, file + ".sha256": 0o644} {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != mode {
			t.Errorf("%s mode = %o, want %o", path, fi.Mode().Perm(), mode)
		}
	}
}

// TestSkillStates walks one location through every state.
func TestSkillStates(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	t.Chdir(t.TempDir())
	file := claudeSkill(home)

	status := func(want string) {
		t.Helper()
		out := mustRun(t, "skill", "status")
		if !hasLine(out, "claude user", want, filepath.Dir(file)) {
			t.Errorf("status should say %s:\n%s", want, out)
		}
		if n := strings.Count(out, "\n"); n != 4 {
			t.Errorf("status should have one line for each of the 4 locations, got %d:\n%s", n, out)
		}
	}
	install := func(want string, args ...string) string {
		t.Helper()
		out := mustRun(t, append([]string{"skill", "install", "--agent", "claude"}, args...)...)
		if !hasLine(out, "claude user", want, filepath.Dir(file)) {
			t.Errorf("install should say %s:\n%s", want, out)
		}
		return out
	}

	status("missing")
	install("installed")
	status("current")
	install("current")

	installOld(t, file)
	status("outdated")
	install("updated")
	status("current")

	const mine = "my own notes\n"
	mustWrite(t, file, mine)
	status("modified")
	if out := install("modified"); !strings.Contains(out, "--force") {
		t.Errorf("a skill left alone should name --force:\n%s", out)
	}
	if out := mustRun(t, "skill", "uninstall"); !hasLine(out, "claude user modified") {
		t.Errorf("uninstall should report the edited skill:\n%s", out)
	}
	if readFile(t, file) != mine {
		t.Fatal("an edited skill was changed without --force")
	}
	install("updated", "--force")
	status("current")

	if out := mustRun(t, "skill", "uninstall"); !hasLine(out, "claude user removed") {
		t.Errorf("uninstall should say removed:\n%s", out)
	}
	status("missing")
}

// TestSkillUninstall_Folders: folders that are left empty go, so that the
// next install does not take them for an agent. Folders in use stay.
func TestSkillUninstall_Folders(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	settings := filepath.Join(home, ".claude", "settings.json")
	mustWrite(t, settings, "{}")
	mustRun(t, "skill", "install", "--agent", "all")
	mustRun(t, "skill", "uninstall")
	if !exists(settings) || exists(filepath.Join(home, ".claude", "skills")) || exists(filepath.Join(home, ".agents")) {
		t.Error("uninstall should remove empty folders and keep the others")
	}

	// A record left behind by a skill deleted by hand is cleaned up too.
	mustRun(t, "skill", "install", "--agent", "codex")
	if err := os.Remove(sharedSkill(home)); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, "skill", "uninstall"); !hasLine(out, "codex user missing") || exists(filepath.Join(home, ".agents")) {
		t.Errorf("the leftover record should be removed:\n%s", out)
	}
}

func TestSkill_NoRecordIsModified(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	file := claudeSkill(home)
	const theirs = "a skill from somewhere else\n"
	mustWrite(t, file, theirs)
	if out := mustRun(t, "skill", "install"); !hasLine(out, "claude user modified") {
		t.Errorf("a skill openalgo did not write should be reported as modified:\n%s", out)
	}
	if readFile(t, file) != theirs || exists(file+".sha256") {
		t.Error("install changed a skill openalgo did not write")
	}
	mustRun(t, "skill", "uninstall")
	if !exists(file) {
		t.Error("uninstall removed a skill openalgo did not write")
	}
}

// TestSkillInstall_AdoptsIdenticalSkill: a skill with the text of this binary
// holds no edits to protect, so install only puts its record right. Without
// that it would count as edited and never be updated. Until then it is not
// openalgo's to remove.
func TestSkillInstall_AdoptsIdenticalSkill(t *testing.T) {
	for name, record := range map[string]string{"no record": "", "wrong record": "0000  SKILL.md\n"} {
		t.Run(name, func(t *testing.T) {
			isolateConfig(t)
			home := isolateHome(t)
			file := claudeSkill(home)
			mustWrite(t, file, openalgocli.Skill)
			if record != "" {
				mustWrite(t, file+".sha256", record)
			}
			if out := mustRun(t, "skill", "uninstall"); !hasLine(out, "claude user modified") || !exists(file) {
				t.Errorf("uninstall must leave a skill without a matching record:\n%s", out)
			}
			if out := mustRun(t, "skill", "install"); !hasLine(out, "claude user current") {
				t.Errorf("install should report current:\n%s", out)
			}
			if out := mustRun(t, "skill", "status"); !hasLine(out, "claude user current") {
				t.Errorf("status after install should be current:\n%s", out)
			}
			if readFile(t, file) != openalgocli.Skill {
				t.Error("install changed the skill")
			}
		})
	}
}

func TestSkillUninstall_KeepsOtherFiles(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	mustRun(t, "skill", "install", "--agent", "all")
	notes := filepath.Join(filepath.Dir(claudeSkill(home)), "notes.md")
	mustWrite(t, notes, "mine")
	mustRun(t, "skill", "uninstall", "--agent", "claude")
	if exists(claudeSkill(home)) || exists(claudeSkill(home)+".sha256") || !exists(notes) {
		t.Error("uninstall should remove its own two files and nothing else")
	}
	if !exists(sharedSkill(home)) {
		t.Error("--agent claude should leave the codex copy")
	}
}

// TestSkill_Symlinks checks that nothing is written or removed through a
// link, at any level below the home folder, even with --force.
func TestSkill_Symlinks(t *testing.T) {
	for _, link := range []string{
		".claude",
		filepath.Join(".claude", "skills"),
		filepath.Join(".claude", "skills", "openalgo-cli"),
		filepath.Join(".claude", "skills", "openalgo-cli", "SKILL.md"),
		filepath.Join(".claude", "skills", "openalgo-cli", "SKILL.md.sha256"),
	} {
		t.Run(link, func(t *testing.T) {
			isolateConfig(t)
			home := isolateHome(t)
			// Install for real, then move part of it away behind a link.
			mustRun(t, "skill", "install", "--agent", "claude")
			installOld(t, claudeSkill(home))
			before := readFile(t, claudeSkill(home))
			target := filepath.Join(t.TempDir(), "elsewhere")
			if err := os.Rename(filepath.Join(home, link), target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(home, link)); err != nil {
				t.Skipf("cannot create a symbolic link here: %v", err)
			}

			for _, args := range [][]string{
				{"skill", "install", "--agent", "claude"},
				{"skill", "install", "--agent", "claude", "--force"},
				{"skill", "uninstall"},
				{"skill", "status"},
			} {
				out := mustRun(t, args...)
				if !hasLine(out, "claude user modified") || !strings.Contains(out, "symbolic link") {
					t.Errorf("%v should report the link:\n%s", args, out)
				}
			}
			if readFile(t, claudeSkill(home)) != before {
				t.Error("the skill behind the link was changed")
			}
		})
	}
}

// TestSkill_DanglingSymlink: a link to nowhere is not a missing skill.
func TestSkill_DanglingSymlink(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	file := claudeSkill(home)
	mustMkdir(t, filepath.Dir(file))
	target := filepath.Join(t.TempDir(), "new.md")
	if err := os.Symlink(target, file); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
	mustRun(t, "skill", "install", "--agent", "claude", "--force")
	if exists(target) {
		t.Error("the skill was written through a dangling link")
	}
}

// TestSkillInstall_ErrorDoesNotStopTheOthers: one bad location is a failure,
// but the other agent still gets its skill.
func TestSkillInstall_ErrorDoesNotStopTheOthers(t *testing.T) {
	isolateConfig(t)
	home := isolateHome(t)
	mustWrite(t, filepath.Join(home, ".claude"), "a file where the folder should be")
	_, _, err := runOperational(t, "skill", "install", "--agent", "all")
	if err == nil {
		t.Error("expected an error for claude")
	}
	if !exists(sharedSkill(home)) {
		t.Error("codex should still be installed")
	}
}

func TestSkillShow(t *testing.T) {
	isolateConfig(t)
	isolateHome(t)
	if out := mustRun(t, "skill", "show"); out != openalgocli.Skill {
		t.Errorf("show printed %d bytes, want the embedded skill of %d", len(out), len(openalgocli.Skill))
	}
}

func TestSkillCommandRegistered(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"skill", "install"})
	if err != nil || c.Name() != "install" {
		t.Fatalf("skill install is not registered: %v", err)
	}
	if c.Parent().GroupID != "util" {
		t.Errorf("group = %q, want util", c.Parent().GroupID)
	}
}

// TestRefreshSkill: after an update only copies that openalgo wrote and
// nobody edited are refreshed.
func TestRefreshSkill(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, home string)
		want  []string
	}{
		{"none installed", func(t *testing.T, home string) { mustMkdir(t, filepath.Join(home, ".claude")) }, nil},
		{"one installed", func(t *testing.T, home string) { installOld(t, claudeSkill(home)) }, []string{"claude"}},
		{"both installed", func(t *testing.T, home string) {
			installOld(t, claudeSkill(home))
			installOld(t, sharedSkill(home))
		}, []string{"claude", "codex"}},
		{"edited", func(t *testing.T, home string) {
			installOld(t, claudeSkill(home))
			mustWrite(t, claudeSkill(home), "edited")
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := isolateHome(t)
			c.setup(t, home)
			var got []string
			var notes bytes.Buffer
			refreshSkill(&notes, func(agent string) error {
				got = append(got, agent)
				return nil
			})
			if !slices.Equal(got, c.want) || notes.Len() != 0 {
				t.Errorf("refreshed %v, want %v; notes %q", got, c.want, notes.String())
			}
		})
	}

	t.Run("failure is a note", func(t *testing.T) {
		home := isolateHome(t)
		installOld(t, claudeSkill(home))
		var notes bytes.Buffer
		refreshSkill(&notes, func(string) error { return errors.New("exit status 1") })
		if !strings.Contains(notes.String(), "openalgo skill install") {
			t.Errorf("note = %q", notes.String())
		}
	})
}

// TestUpgradeThenRefresh: `openalgo update` refreshes the installed skills
// after the upgrade, and only if it worked.
func TestUpgradeThenRefresh(t *testing.T) {
	failed := errors.New("upgrade command failed")
	cases := []struct {
		name    string
		upgrade error
		want    []string
	}{
		{"upgrade worked", nil, []string{"upgrade", "refresh claude"}},
		{"upgrade failed", failed, []string{"upgrade"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			installOld(t, claudeSkill(isolateHome(t)))
			var steps []string
			err := upgradeThenRefresh(io.Discard, func() error {
				steps = append(steps, "upgrade")
				return c.upgrade
			}, func(agent string) error {
				steps = append(steps, "refresh "+agent)
				return nil
			})
			if !errors.Is(err, c.upgrade) || !slices.Equal(steps, c.want) {
				t.Errorf("err = %v, steps = %v, want %v and %v", err, steps, c.upgrade, c.want)
			}
		})
	}
}

func TestUpgradedBinary(t *testing.T) {
	cases := []struct{ goos, dir, want string }{
		{"linux", "/usr/local/bin", "/usr/local/bin/openalgo"},
		{goosWindows, `C:\Users\u\AppData\Local\Programs\openalgo`, `C:\Users\u\AppData\Local\Programs\openalgo\openalgo.exe`},
		// Homebrew installs each version in its own folder and links it.
		{"darwin", "/opt/homebrew/Cellar/openalgo-cli/0.1.0/bin", "/opt/homebrew/bin/openalgo"},
	}
	for _, c := range cases {
		if got := upgradedBinary(c.goos, c.dir); got != c.want {
			t.Errorf("upgradedBinary(%q, %q) = %q, want %q", c.goos, c.dir, got, c.want)
		}
	}
}
