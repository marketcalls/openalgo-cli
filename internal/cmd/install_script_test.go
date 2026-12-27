package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeInstall is one run of install.sh on a made-up computer. The commands that ask
// the system and the network are scripts, so nothing is downloaded.
type fakeInstall struct {
	t                       *testing.T
	release, bin, home, dir string
}

const fakeProgram = "#!/bin/sh\n[ \"$1\" = version ] && echo 9.9.9\nexit 0\n"

func newFakeInstall(t *testing.T, system, machine string) *fakeInstall {
	t.Helper()
	if runtime.GOOS == goosWindows {
		t.Skip("install.sh is for macOS and Linux")
	}
	f := &fakeInstall{t: t, release: t.TempDir(), bin: t.TempDir(), home: t.TempDir()}
	f.dir = filepath.Join(f.home, ".local", "bin")
	f.script(filepath.Join(f.release, "openalgo"), fakeProgram)
	f.command("curl", "# curl -fsSL -o FILE URL\necho \"$4\" >> \"$HOME/asked\"\ncp \""+f.release+"/${4##*/}\" \"$3\"")
	f.command("uname", "[ \"$1\" = -m ] && echo "+machine+" || echo "+system)
	f.command("sysctl", "exit 1")
	pack := exec.Command("sh", "-c", `set -e
cd "$1"
for target in darwin_amd64 darwin_arm64 linux_amd64 linux_arm64; do
	for version in 9.9.9 0.0.3; do tar -czf "openalgo-cli_${version}_$target.tar.gz" openalgo; done
done
if command -v sha256sum >/dev/null 2>&1; then sha256sum *.tar.gz; else shasum -a 256 *.tar.gz; fi > checksums.txt`, "sh", f.release)
	if out, err := pack.CombinedOutput(); err != nil {
		t.Fatalf("packing the fake release: %v\n%s", err, out)
	}
	return f
}

func (f *fakeInstall) script(path, text string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeInstall) command(name, body string) {
	f.t.Helper()
	f.script(filepath.Join(f.bin, name), "#!/bin/sh\n"+body+"\n")
}

// run runs the script. env comes last, so it can change every variable.
func (f *fakeInstall) run(env ...string) (string, error) {
	f.t.Helper()
	install := exec.Command("sh", filepath.Join(projectRoot(), "install.sh"))
	install.Env = append([]string{
		"PATH=" + f.bin + string(os.PathListSeparator) + "/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + f.home, "SHELL=/bin/zsh",
		"OPENALGO_CLI_VERSION=v9.9.9", "OPENALGO_INSTALL_DIR=" + f.dir,
	}, env...)
	out, err := install.CombinedOutput()
	return string(out), err
}

// asked is what was fetched.
func (f *fakeInstall) asked() string {
	raw, _ := os.ReadFile(filepath.Join(f.home, "asked"))
	return string(raw)
}

func TestInstallScript_MacOSVersion(t *testing.T) {
	for _, c := range []struct {
		name, system, macOS, version string
		stops                        bool
	}{
		{"macOS 11", "Darwin", "11.7.10", "v9.9.9", true},
		{"macOS 10", "Darwin", "10.15.7", "v9.9.9", true},
		{"macOS 11 with the last version for it", "Darwin", "11.7.10", "v0.0.3", false},
		{"macOS 12", "Darwin", "12.0", "v9.9.9", false},
		{"macOS 26", "Darwin", "26.6.2", "v9.9.9", false},
		{"no answer", "Darwin", "", "v9.9.9", false},
		{"Linux", "Linux", "11.7.10", "v9.9.9", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeInstall(t, c.system, "arm64")
			f.command("sw_vers", "echo '"+c.macOS+"'")
			out, err := f.run("OPENALGO_CLI_VERSION=" + c.version)
			if !c.stops {
				if err != nil || !exists(filepath.Join(f.dir, "openalgo")) {
					t.Fatalf("not installed: %v\n%s", err, out)
				}
				return
			}
			if err == nil || exists(f.dir) || f.asked() != "" {
				t.Errorf("it went on: %v\n%s\nasked for: %s", err, out, f.asked())
			}
			for _, want := range []string{"needs macOS 12 or newer", "this is macOS " + c.macOS, "OPENALGO_CLI_VERSION=v0.0.3"} {
				if !strings.Contains(out, want) {
					t.Errorf("it does not say %q:\n%s", want, out)
				}
			}
		})
	}
}

// A folder that is not on PATH is the usual case on a new Mac. The last line must work
// as it is written, and the note must hold for the next window too.
func TestInstallScript_Path(t *testing.T) {
	for _, c := range []struct{ name, system, shell, file, line string }{
		{"zsh", "Darwin", "/bin/zsh", "~/.zshrc", "export PATH="},
		{"bash on macOS", "Darwin", "/bin/bash", "~/.bash_profile", "export PATH="},
		{"bash on Linux", "Linux", "/usr/bin/bash", "~/.bashrc", "export PATH="},
		{"fish", "Linux", "/usr/bin/fish", "", "fish_add_path"},
		{"another shell", "Linux", "/bin/ash", "~/.profile", "export PATH="},
		{"no shell", "Linux", "", "~/.profile", "export PATH="},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeInstall(t, c.system, "arm64")
			f.command("sw_vers", "echo 15.0")
			out, err := f.run("SHELL=" + c.shell)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			program := filepath.Join(f.dir, "openalgo")
			for _, want := range []string{"not on your PATH", c.line, c.file, "Next: " + program + " profile login"} {
				if !strings.Contains(out, want) {
					t.Errorf("it does not say %q:\n%s", want, out)
				}
			}
			if c.file == "" {
				return
			}
			// The line works when it is pasted, and the shell then finds the program.
			var line string
			for l := range strings.Lines(out) {
				if strings.Contains(l, ">> "+c.file) {
					line = strings.TrimSpace(l)
				}
			}
			check := exec.Command("sh", "-c", line+"\n. "+strings.Replace(c.file, "~", f.home, 1)+"\ncommand -v openalgo")
			check.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + f.home}
			if found, err := check.CombinedOutput(); err != nil || strings.TrimSpace(string(found)) != program {
				t.Errorf("after %q the shell finds %q: %v", line, found, err)
			}
		})
	}

	t.Run("on PATH", func(t *testing.T) {
		f := newFakeInstall(t, "Linux", "x86_64")
		out, err := f.run("PATH=" + f.bin + ":/usr/bin:/bin:" + f.dir)
		if err != nil || strings.Contains(out, "on your PATH") || !strings.Contains(out, "Next: openalgo profile login") {
			t.Errorf("%v\n%s", err, out)
		}
	})
	t.Run("on PATH, on a small system without cmp", func(t *testing.T) {
		f := newFakeInstall(t, "Linux", "x86_64")
		f.command("cmp", "exit 127")
		out, err := f.run("PATH=" + f.bin + ":/usr/bin:/bin:" + f.dir)
		if err != nil || strings.Contains(out, "finds another") || !strings.Contains(out, "Next: openalgo profile login") {
			t.Errorf("%v\n%s", err, out)
		}
	})
	t.Run("a relative folder", func(t *testing.T) {
		f := newFakeInstall(t, "Linux", "x86_64")
		t.Chdir(f.home)
		out, err := f.run("OPENALGO_INSTALL_DIR=tools/")
		if err != nil || !exists(filepath.Join(f.home, "tools", "openalgo")) || strings.Contains(out, "\"tools") || strings.Contains(out, "Next: tools") {
			t.Errorf("%v\n%s", err, out)
		}
	})
	t.Run("another one comes first", func(t *testing.T) {
		f := newFakeInstall(t, "Linux", "x86_64")
		f.command("openalgo", "echo 0.0.3")
		out, err := f.run("PATH=" + f.bin + ":/usr/bin:/bin:" + f.dir)
		first := filepath.Join(f.bin, "openalgo")
		if err != nil || !strings.Contains(out, "finds another openalgo first: "+first) || !strings.Contains(out, "Next: "+f.dir+"/openalgo profile login") {
			t.Errorf("%v\n%s", err, out)
		}
	})
}

func TestInstallScript_Folder(t *testing.T) {
	t.Run("not writable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root may write everywhere")
		}
		f := newFakeInstall(t, "Linux", "x86_64")
		locked := filepath.Join(f.home, "locked")
		mustMkdir(t, locked)
		if err := os.Chmod(locked, 0o555); err != nil {
			t.Fatal(err)
		}
		out, err := f.run("OPENALGO_INSTALL_DIR=" + locked)
		if err == nil || f.asked() != "" || !strings.Contains(out, "cannot write to "+locked) || !strings.Contains(out, "OPENALGO_INSTALL_DIR") {
			t.Errorf("%v\n%s\nasked for: %s", err, out, f.asked())
		}
	})
	// The folder of the server is often called openalgo, like the program.
	t.Run("a folder has the name of the program", func(t *testing.T) {
		f := newFakeInstall(t, "Linux", "x86_64")
		server := filepath.Join(f.home, "openalgo")
		mustMkdir(t, server)
		out, err := f.run("OPENALGO_INSTALL_DIR=" + f.home)
		if err == nil || f.asked() != "" || !strings.Contains(out, server+" is a folder") || !strings.Contains(out, "OPENALGO_INSTALL_DIR") {
			t.Errorf("%v\n%s\nasked for: %s", err, out, f.asked())
		}
		if inside, err := os.ReadDir(server); err != nil || len(inside) > 0 {
			t.Errorf("the folder was changed: %v, %v", inside, err)
		}
	})
	t.Run("the old program is replaced as a whole", func(t *testing.T) {
		f := newFakeInstall(t, "Linux", "x86_64")
		mustWrite(t, filepath.Join(f.dir, "openalgo"), "the old one")
		// A window that is open goes on with the file it was started from.
		open, err := os.Open(filepath.Join(f.dir, "openalgo"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = open.Close() }()
		if out, err := f.run(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		was := make([]byte, 64)
		n, _ := open.Read(was)
		if string(was[:n]) != "the old one" {
			t.Errorf("the open program was changed to %q", was[:n])
		}
		if got := readFile(t, filepath.Join(f.dir, "openalgo")); got != fakeProgram {
			t.Errorf("installed %q", got)
		}
		if left, _ := filepath.Glob(filepath.Join(f.dir, ".openalgo*")); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	})
}

func TestInstallScript_Target(t *testing.T) {
	for _, c := range []struct {
		name, system, machine, version, arm, want string
	}{
		{"Apple silicon", "Darwin", "arm64", "v9.9.9", "", "v9.9.9/openalgo-cli_9.9.9_darwin_arm64"},
		// A terminal that is itself translated calls the computer an Intel one.
		{"Apple silicon, translated", "Darwin", "x86_64", "v9.9.9", "1", "v9.9.9/openalgo-cli_9.9.9_darwin_arm64"},
		{"Intel Mac", "Darwin", "x86_64", "v9.9.9", "0", "v9.9.9/openalgo-cli_9.9.9_darwin_amd64"},
		{"a version without v", "Linux", "x86_64", "9.9.9", "", "v9.9.9/openalgo-cli_9.9.9_linux_amd64"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeInstall(t, c.system, c.machine)
			f.command("sw_vers", "echo 15.0")
			if c.arm != "" {
				f.command("sysctl", "echo "+c.arm)
			}
			if out, err := f.run("OPENALGO_CLI_VERSION=" + c.version); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if !strings.Contains(f.asked(), "/releases/download/"+c.want+".tar.gz") {
				t.Errorf("asked for\n%swant %s", f.asked(), c.want)
			}
		})
	}
}

// Somebody who has logged in before, or runs `openalgo update`, is not sent to the
// login again.
func TestInstallScript_AfterAnUpdate(t *testing.T) {
	f := newFakeInstall(t, "Linux", "x86_64")
	mustMkdir(t, filepath.Join(f.home, ".config", "openalgo", "profiles"))
	out, err := f.run()
	if err != nil || strings.Contains(out, "profile login") || !strings.Contains(out, "releases/tag/v9.9.9") {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestInstallScript_BadChecksum(t *testing.T) {
	f := newFakeInstall(t, "Linux", "x86_64")
	mustWrite(t, filepath.Join(f.dir, "openalgo"), "the old one")
	if err := os.WriteFile(filepath.Join(f.release, "openalgo-cli_9.9.9_linux_amd64.tar.gz"), []byte("something else"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := f.run()
	if err == nil || !strings.Contains(out, "checksum mismatch") || readFile(t, filepath.Join(f.dir, "openalgo")) != "the old one" {
		t.Errorf("%v\n%s", err, out)
	}
}

// From PowerShell 7.5 on, a plain $null given to this method stores an empty variable in
// the settings of the user in place of removing it.
func TestInstallPS1LeavesNoVariableBehind(t *testing.T) {
	text, err := os.ReadFile(filepath.Join(projectRoot(), "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(text), "SetEnvironmentVariable('OPENALGO_INSTALL_NOTICE', $null") {
		t.Error("the variable that announces the new Path would stay behind")
	}
}
