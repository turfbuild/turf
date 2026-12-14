package main

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// turf aligns with Terraform/OpenTofu on the *path*: `up` and `destroy` operate
// on the current directory (retarget with -C/--chdir), never a positional path.
// But positional args ARE accepted now — they are freeform *instructions* that
// steer the plan (joined into the server prompt's instructions argument), not a
// path. Guard both halves: zero args is fine, and arbitrary positional args are
// accepted rather than rejected.
func TestUpDestroyAcceptInstructionArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{"up", newUpCmd},
		{"destroy", newDestroyCmd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.cmd()
			if err := cmd.Args(cmd, nil); err != nil {
				t.Fatalf("%s should accept zero args, got: %v", tc.name, err)
			}
			if err := cmd.Args(cmd, []string{"replace", "the", "vpc"}); err != nil {
				t.Fatalf("%s should accept positional instruction args, got: %v", tc.name, err)
			}
		})
	}
}

// TestUpDestroyInstructionsReachArgs verifies how the CLI surfaces freeform
// instructions to the RunE, including the `turf up -- <text>` form: cobra strips
// the -- and forwards the remainder as positional args, which RunE joins into
// the instructions argument. This is what lets instructions that start with a
// dash (e.g. `-var-file=...`) pass through without being parsed as flags.
func TestUpDestroyInstructionsReachArgs(t *testing.T) {
	cases := []struct {
		name     string
		argv     []string
		wantJoin string
	}{
		{"none", nil, ""},
		{"plain", []string{"replace", "the", "vpc"}, "replace the vpc"},
		{"single quoted", []string{"replace aws_s3_bucket.assets"}, "replace aws_s3_bucket.assets"},
		{"dash dash guards dash-leading text", []string{"--", "-var-file=env/staging.tfvars", "now"}, "-var-file=env/staging.tfvars now"},
	}
	for _, ctor := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{"up", newUpCmd},
		{"destroy", newDestroyCmd},
	} {
		for _, tc := range cases {
			t.Run(ctor.name+"/"+tc.name, func(t *testing.T) {
				cmd := ctor.cmd()
				var got string
				captured := false
				// Swap in a capturing RunE so we exercise cobra's real arg/`--`
				// parsing without building a runtime.
				cmd.RunE = func(_ *cobra.Command, args []string) error {
					got = strings.Join(args, " ")
					captured = true
					return nil
				}
				cmd.SetArgs(tc.argv)
				if err := cmd.Execute(); err != nil {
					t.Fatalf("execute %v: %v", tc.argv, err)
				}
				if !captured {
					t.Fatalf("RunE did not run for %v", tc.argv)
				}
				if got != tc.wantJoin {
					t.Errorf("joined instructions = %q, want %q", got, tc.wantJoin)
				}
			})
		}
	}
}

// --stack names the configuration's stack on up and destroy, with TURF_STACK as
// its default. The name is checked against a stack name's alphabet, and a bad one
// is refused naming where it came from.
func TestStackFlag(t *testing.T) {
	for _, ctor := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{"up", newUpCmd},
		{"destroy", newDestroyCmd},
	} {
		for _, tc := range []struct {
			name    string
			env     string
			argv    []string
			want    string
			wantErr string
		}{
			{name: "neither", want: ""},
			{name: "the flag", argv: []string{"--stack", "network"}, want: "network"},
			{name: "every allowed character", argv: []string{"--stack", "Net_work-2"}, want: "Net_work-2"},
			{name: "the variable", env: "network", want: "network"},
			{name: "the flag wins over the variable", env: "network", argv: []string{"--stack", "edge"}, want: "edge"},
			{name: "an empty flag means no stack", env: "network", argv: []string{"--stack", ""}, want: ""},
			{name: "a bad flag", argv: []string{"--stack", "my stack"}, wantErr: `--stack "my stack" is not a stack name`},
			{name: "a dot", argv: []string{"--stack", "network.prod"}, wantErr: `--stack "network.prod" is not a stack name`},
			{name: "a bad variable", env: "my/stack", wantErr: `TURF_STACK "my/stack" is not a stack name`},
			{name: "a bad variable under a good flag is not read", env: "my/stack", argv: []string{"--stack", "network"}, want: "network"},
		} {
			t.Run(ctor.name+"/"+tc.name, func(t *testing.T) {
				t.Setenv("TURF_STACK", tc.env)
				cmd := ctor.cmd()
				if err := cmd.ParseFlags(tc.argv); err != nil {
					t.Fatalf("parse %v: %v", tc.argv, err)
				}
				got, err := stackName(cmd)
				if tc.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
						t.Fatalf("stackName = %q, %v; want an error containing %q", got, err, tc.wantErr)
					}
					return
				}
				if err != nil || got != tc.want {
					t.Errorf("stackName = %q, %v; want %q", got, err, tc.want)
				}
			})
		}
	}
}

// A bad stack name stops the run at once: the command returns the refusal
// without starting a worktree, a model or the server (none is configured here, so
// a run that got further would fail with another error).
func TestBadStackNameStopsTheRun(t *testing.T) {
	for _, ctor := range []struct {
		name string
		cmd  func() *cobra.Command
	}{
		{"up", newUpCmd},
		{"destroy", newDestroyCmd},
	} {
		t.Run(ctor.name+"/flag", func(t *testing.T) {
			t.Setenv("TURF_STACK", "")
			cmd := ctor.cmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs([]string{"--stack", "my stack", "--yes"})
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), `--stack "my stack" is not a stack name`) {
				t.Fatalf("%s --stack 'my stack' = %v, want the refusal", ctor.name, err)
			}
		})
		t.Run(ctor.name+"/variable", func(t *testing.T) {
			t.Setenv("TURF_STACK", "my stack")
			cmd := ctor.cmd()
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(nil)
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), `TURF_STACK "my stack" is not a stack name`) {
				t.Fatalf("TURF_STACK='my stack' %s = %v, want the refusal", ctor.name, err)
			}
		})
	}
}

// chat and exec take a stack's name in words: they have no --stack, so
// TURF_STACK is read by neither.
func TestStackFlagIsUpAndDestroyOnly(t *testing.T) {
	t.Setenv("TURF_STACK", "network")
	for name, cmd := range map[string]*cobra.Command{"chat": newChatCmd(), "exec": newExecCmd(), "root": newRootCmd()} {
		if cmd.Flags().Lookup("stack") != nil || cmd.PersistentFlags().Lookup("stack") != nil {
			t.Errorf("%s has a --stack flag", name)
		}
	}
	for name, cmd := range map[string]*cobra.Command{"up": newUpCmd(), "destroy": newDestroyCmd()} {
		f := cmd.Flags().Lookup("stack")
		if f == nil || f.DefValue != "network" || !strings.Contains(f.Usage, "TURF_STACK") {
			t.Errorf("%s --stack = %+v, want a flag that defaults from TURF_STACK and says so", name, f)
		}
	}
}
