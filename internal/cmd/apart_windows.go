package cmd

import "os/exec"

// apart has nothing to do: rundll32 passes the link on and never uses the console.
func apart(*exec.Cmd) {}
