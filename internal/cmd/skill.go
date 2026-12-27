package cmd

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	openalgocli "github.com/marketcalls/openalgo-cli"
	"github.com/marketcalls/openalgo-cli/internal/cmdutil"
	"github.com/spf13/cobra"
)

// skillName is the folder the skill is installed in. The skill's front
// matter carries the same name.
const skillName = "openalgo-cli"

// Values of --agent.
const (
	agentClaude = "claude"
	agentCodex  = "codex"
	agentAll    = "all"
)

const (
	scopeUser    = "user"
	scopeProject = "project"
)

// States of the skill in one location.
const (
	skillCurrent  = "current"
	skillOutdated = "outdated" // written by another version of the CLI
	skillModified = "modified" // edited, or not written by the CLI
	skillMissing  = "missing"
)

var skillCmd = &cobra.Command{
	Use:   "skill",
	Short: "Teach coding agents on this machine to use the CLI",
	Long: `Install the OpenAlgo CLI skill for coding agents. The skill is a text file that
tells an agent how to use this CLI. It is part of the openalgo binary, so it
always matches the installed version.

  Agent   User folder                       Project folder
  claude  ~/.claude/skills/openalgo-cli     .claude/skills/openalgo-cli
  codex   ~/.agents/skills/openalgo-cli     .agents/skills/openalgo-cli

Other agents also read the .agents folder. If CLAUDE_CONFIG_DIR is set, it
replaces ~/.claude. A skill that was edited by hand, or that openalgo did not
write, is never replaced without --force. Nothing is written through a
symbolic link.`,
	GroupID:     "util",
	Annotations: map[string]string{"no-auth": boolTrue},
}

var skillInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Write or update the skill for the agents on this machine",
	Long: `Write the skill for each coding agent found on this machine: one whose settings
folder exists or whose command is on PATH. A skill from another version of the
CLI is updated. One that was edited by hand is left alone and reported as
modified, unless --force is given.`,
	Example: `  openalgo skill install
  openalgo skill install --agent claude
  openalgo skill install --agent all --project
  openalgo skill install --force`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		locations, err := selectSkillLocations(cmd)
		if err != nil {
			return err
		}
		if !cmdutil.Changed(cmd, "agent") {
			found := locations[:0]
			for _, l := range locations {
				if l.agentFound() {
					found = append(found, l)
				}
			}
			locations = found
		}
		w := cmd.OutOrStdout()
		if len(locations) == 0 {
			suggest := "openalgo skill install --agent all"
			if cmdutil.Bool(cmd, "project") {
				suggest += " --project"
			}
			_, err := fmt.Fprintf(w, "No coding agent found, nothing written. To write the skill anyway, run `%s`.\n", suggest)
			return err
		}
		force := cmdutil.Bool(cmd, "force")
		return eachSkill(w, locations, func(l skillLocation) (string, string, error) {
			return l.install(force)
		})
	},
}

var skillStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether the skill is installed and up to date",
	Long: `Show the skill in each user folder and in the current project folder:

  current   the skill of this version of the CLI
  outdated  written by another version; run ` + "`openalgo skill install`" + `
  modified  edited by hand, not written by openalgo, or a symbolic link
  missing   not installed`,
	Example: `  openalgo skill status`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		locations, err := allSkillLocations()
		if err != nil {
			return err
		}
		return eachSkill(cmd.OutOrStdout(), locations, skillLocation.state)
	},
}

var skillUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Remove the skill files that openalgo wrote",
	Long: `Remove the skill for every agent, or for the one given with --agent. Only files
that openalgo wrote are removed. A skill that was edited by hand is left alone
and reported as modified.`,
	Example: `  openalgo skill uninstall
  openalgo skill uninstall --agent codex
  openalgo skill uninstall --project`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		locations, err := selectSkillLocations(cmd)
		if err != nil {
			return err
		}
		return eachSkill(cmd.OutOrStdout(), locations, skillLocation.uninstall)
	},
}

var skillShowCmd = &cobra.Command{
	Use:     "show",
	Short:   "Print the skill, to give it to any other agent",
	Example: `  openalgo skill show`,
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		_, err := io.WriteString(cmd.OutOrStdout(), openalgocli.Skill)
		return err
	},
}

func init() {
	skillInstallCmd.Flags().String("agent", "", "Agent to install for: claude, codex or all (default: the agents found on this machine)")
	skillInstallCmd.Flags().Bool("force", false, "Replace a skill that was edited by hand")
	skillUninstallCmd.Flags().String("agent", "", "Agent to uninstall for: claude, codex or all (default: all)")
	for _, c := range []*cobra.Command{skillInstallCmd, skillUninstallCmd} {
		c.Flags().Bool("project", false, "Use the current folder instead of the user folders")
		_ = c.RegisterFlagCompletionFunc("agent", cobra.FixedCompletions([]string{agentClaude, agentCodex, agentAll}, cobra.ShellCompDirectiveNoFileComp))
	}
	skillCmd.AddCommand(skillInstallCmd, skillStatusCmd, skillUninstallCmd, skillShowCmd)
	rootCmd.AddCommand(skillCmd)
}

// skillLocation is one folder the skill can be installed in.
type skillLocation struct {
	agent string // value of --agent, also the agent's command
	scope string // scopeUser or scopeProject
	// signs are folders that exist when the agent is in use.
	signs []string
	// path holds every folder from the first one below the home, settings or
	// project folder down to the skill's own. None may be a symbolic link.
	path []string
}

// skillLocations lists every location. The OS, environment and folders are
// parameters so the paths of each OS can be tested on any other.
func skillLocations(goos string, getenv func(string) string, home, cwd string) []skillLocation {
	claudePath := pathsBelow(goos, home, ".claude", "skills", skillName)
	claudeSigns := claudePath[:1]
	if dir := getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		claudePath = pathsBelow(goos, dir, "skills", skillName)
		claudeSigns = []string{dir}
	}
	sharedPath := pathsBelow(goos, home, ".agents", "skills", skillName)
	codexSettings := pathsBelow(goos, home, ".codex")[0]
	if dir := getenv("CODEX_HOME"); dir != "" {
		codexSettings = dir
	}
	codexSigns := []string{codexSettings, sharedPath[0]}
	return []skillLocation{
		{agentClaude, scopeUser, claudeSigns, claudePath},
		{agentCodex, scopeUser, codexSigns, sharedPath},
		{agentClaude, scopeProject, claudeSigns, pathsBelow(goos, cwd, ".claude", "skills", skillName)},
		{agentCodex, scopeProject, codexSigns, pathsBelow(goos, cwd, ".agents", "skills", skillName)},
	}
}

// pathsBelow returns base/a, base/a/b, ... for the names a, b, ... with the
// path separator of goos.
func pathsBelow(goos, base string, names ...string) []string {
	sep, trim := "/", "/"
	if goos == goosWindows {
		sep, trim = `\`, `\/`
	}
	p := strings.TrimRight(base, trim)
	var out []string
	for _, name := range names {
		p += sep + name
		out = append(out, p)
	}
	return out
}

func allSkillLocations() ([]skillLocation, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("finding the home folder: %w", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("finding the current folder: %w", err)
	}
	return skillLocations(runtime.GOOS, os.Getenv, home, cwd), nil
}

// selectSkillLocations applies --agent and --project. Without --agent it
// returns the locations of every agent.
func selectSkillLocations(cmd *cobra.Command) ([]skillLocation, error) {
	agent := cmdutil.Str(cmd, "agent")
	switch agent {
	case agentClaude, agentCodex, agentAll:
	default:
		if cmdutil.Changed(cmd, "agent") {
			return nil, fmt.Errorf("--agent: %q is not one of: claude, codex or all", agent)
		}
		agent = agentAll
	}
	scope := scopeUser
	if cmdutil.Bool(cmd, "project") {
		scope = scopeProject
	}
	locations, err := allSkillLocations()
	if err != nil {
		return nil, err
	}
	var out []skillLocation
	for _, l := range locations {
		if l.scope == scope && (agent == agentAll || agent == l.agent) {
			out = append(out, l)
		}
	}
	return out, nil
}

// eachSkill runs do for every location and prints one line for each: agent,
// scope, result, folder and an optional note. An error in one location does
// not stop the others.
func eachSkill(w io.Writer, locations []skillLocation, do func(skillLocation) (result, note string, err error)) error {
	var errs []error
	for _, l := range locations {
		result, note, err := do(l)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s skill: %w", l.agent, err))
			continue
		}
		if note != "" {
			note = " (" + note + ")"
		}
		fmt.Fprintf(w, "%-6s  %-7s  %-9s  %s%s\n", l.agent, l.scope, result, l.dir(), note)
	}
	return errors.Join(errs...)
}

func (l skillLocation) dir() string  { return l.path[len(l.path)-1] }
func (l skillLocation) file() string { return filepath.Join(l.dir(), "SKILL.md") }

// record is the file that holds the SHA-256 of the skill as it was written,
// in the format of sha256sum.
func (l skillLocation) record() string { return l.file() + ".sha256" }

// agentFound reports whether the agent is used on this machine.
func (l skillLocation) agentFound() bool {
	for _, dir := range l.signs {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return true
		}
	}
	_, err := exec.LookPath(l.agent)
	return err == nil
}

// symlink returns the first symbolic link on the way to the skill, or "".
// Windows directory junctions are reported by Go as irregular files.
func (l skillLocation) symlink() string {
	for _, p := range append(l.path[:len(l.path):len(l.path)], l.file(), l.record()) {
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return p
		}
	}
	return ""
}

// state compares the skill on disk with the record beside it and with the
// skill in this binary.
func (l skillLocation) state() (state, note string, err error) {
	if link := l.symlink(); link != "" {
		return skillModified, "symbolic link, left alone: " + link, nil
	}
	text, err := os.ReadFile(l.file())
	if errors.Is(err, fs.ErrNotExist) {
		return skillMissing, "", nil
	}
	if err != nil {
		return "", "", err
	}
	record, err := os.ReadFile(l.record())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", "", err
	}
	switch {
	case !strings.HasPrefix(string(record), skillSum(text)):
		return skillModified, "", nil
	case string(text) == openalgocli.Skill:
		return skillCurrent, "", nil
	default:
		return skillOutdated, "", nil
	}
}

func skillSum(text []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(text))
}

// install writes the skill unless it is current or not ours to replace.
// force replaces an edited skill, but never a symbolic link.
func (l skillLocation) install(force bool) (result, note string, err error) {
	state, note, err := l.state()
	if err != nil || state == skillCurrent {
		return state, note, err
	}
	if state == skillModified {
		if l.symlink() != "" {
			return state, note, nil
		}
		text, err := os.ReadFile(l.file())
		if err != nil {
			return "", "", err
		}
		// The text of this binary without a matching record, for example
		// after an interrupted install, holds no edits. Write the record only.
		if string(text) == openalgocli.Skill {
			return skillCurrent, "", l.writeRecord()
		}
		if !force {
			return state, "left alone; --force replaces it", nil
		}
	}
	if err := os.MkdirAll(l.dir(), 0o755); err != nil {
		return "", "", err
	}
	if err := writeFileAtomic(l.file(), openalgocli.Skill); err != nil {
		return "", "", err
	}
	if err := l.writeRecord(); err != nil {
		return "", "", err
	}
	if state == skillMissing {
		return "installed", "", nil
	}
	return "updated", "", nil
}

// writeRecord records that the skill on disk is the one in this binary.
func (l skillLocation) writeRecord() error {
	return writeFileAtomic(l.record(), skillSum([]byte(openalgocli.Skill))+"  SKILL.md\n")
}

// uninstall removes the two files install wrote, and the folders that are
// left empty. An empty ~/.claude or ~/.agents that stayed behind would make
// the next install take the agent for present.
func (l skillLocation) uninstall() (result, note string, err error) {
	state, note, err := l.state()
	if err != nil {
		return "", "", err
	}
	if state == skillMissing {
		// The skill was deleted by hand; the record may still be there.
		if os.Remove(l.record()) == nil {
			l.removeEmptyFolders()
		}
		return state, note, nil
	}
	if state == skillModified {
		if note == "" {
			note = "left alone"
		}
		return state, note, nil
	}
	for _, path := range []string{l.file(), l.record()} {
		if err := os.Remove(path); err != nil {
			return "", "", err
		}
	}
	l.removeEmptyFolders()
	return "removed", "", nil
}

func (l skillLocation) removeEmptyFolders() {
	for i := len(l.path) - 1; i >= 0; i-- {
		if os.Remove(l.path[i]) != nil {
			return // it holds other files
		}
	}
}

// writeFileAtomic writes a temp file in the same folder and renames it, so an
// agent never reads half a skill.
func writeFileAtomic(path, text string) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err == nil {
		err = f.Chmod(0o644)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// refreshSkill updates the skill in the user folders after the binary was
// upgraded. install runs `skill install --agent <agent>` with the new binary,
// which holds the new skill. Copies that are missing or edited are left as
// they are, and a failure is only a note: the upgrade itself worked.
func refreshSkill(notes io.Writer, install func(agent string) error) {
	locations, err := allSkillLocations()
	if err != nil {
		return
	}
	for _, l := range locations {
		if l.scope != scopeUser {
			continue
		}
		state, _, err := l.state()
		if err != nil || (state != skillCurrent && state != skillOutdated) {
			continue
		}
		if err := install(l.agent); err != nil {
			fmt.Fprintf(notes, "Note: could not refresh the %s skill (%v). Run `openalgo skill install`.\n", l.agent, err)
		}
	}
}

// printSkillState is the skill section of `openalgo doctor`. Not having the
// skill is not a failure.
func printSkillState(w io.Writer) {
	fmt.Fprintf(w, "\nAgent skill:\n")
	locations, err := allSkillLocations()
	if err != nil {
		fmt.Fprintf(w, "  - unknown: %v\n", err)
		return
	}
	shown := false
	for _, l := range locations {
		if l.scope != scopeUser {
			continue
		}
		state, note, err := l.state()
		if err == nil && state == skillMissing && !l.agentFound() {
			continue
		}
		shown = true
		switch {
		case err != nil:
			fmt.Fprintf(w, "  - %s: unknown (%v)\n", l.agent, err)
		case state == skillCurrent:
			printCheck(w, true, l.agent+": current")
		case state == skillModified && note != "":
			fmt.Fprintf(w, "  - %s: modified (%s)\n", l.agent, note)
		case state == skillModified:
			fmt.Fprintf(w, "  - %s: modified, will not be updated\n", l.agent)
		default:
			fmt.Fprintf(w, "  - %s: %s, run `openalgo skill install`\n", l.agent, state)
		}
	}
	if !shown {
		fmt.Fprintln(w, "  - no coding agent found")
	}
}
