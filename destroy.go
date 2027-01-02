package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/docker/docker-agent/pkg/runtime"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

func newDestroyCmd() *cobra.Command {
	var autoApprove bool

	cmd := &cobra.Command{
		Use:   "destroy [instructions...]",
		Short: "Destroy all managed infrastructure",
		Long: "Destroy all infrastructure resources managed by the HCL configuration in the current directory. Use -C/--chdir to target another directory.\n\n" +
			"Optionally pass freeform instructions to steer the teardown (e.g. `turf destroy only module.staging`, or `turf destroy -- -var-file=env/staging.tfvars` when the text starts with a dash). Instructions are honored within the normal plan/approve flow and never bypass the destroy confirmation.\n\n" +
			"Without a terminal (a pipe, CI) nobody can answer the destroy confirmation, so it is declined and nothing is destroyed; pass --yes to approve it.\n\n" +
			"For a configuration with a stack name, pass the --stack <name> (or TURF_STACK) its up runs used: a destroy without it opens the same state as another, unnamed workspace.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()

			// Checked first: a bad name stops the run before a worktree, the model
			// or the server is started.
			stack, err := stackName(cmd)
			if err != nil {
				return err
			}

			interactive := isatty.IsTerminal(os.Stdout.Fd())

			wt, sessionDir, err := setupRunWorktree(ctx)
			if err != nil {
				return err
			}
			defer cleanupRunWorktree(context.WithoutCancel(ctx), wt, interactive)

			// Resolve the configuration path AFTER any --worktree chdir so the
			// explicit path handed to the server's /destroy prompt (and from
			// there to init) lands inside the worktree — the server never relies
			// on its inherited cwd for the configuration.
			absPath, err := filepath.Abs(".")
			if err != nil {
				return err
			}

			// destroy persists to the session store (so the run shows up in the
			// /sessions browser and can be continued later from chat) but takes
			// no resume flag: each destroy run delivers a fresh /destroy runbook,
			// so the store is only ever the sink here. Store handle unused.
			// On a terminal the lean TUI returns nil however the run ended, so the
			// run's failure is observed here and decides the exit code below.
			failure := &runFailure{}
			rt, _, curator, cleanup, err := createAgentRuntime(ctx, agentOpts{
				model:          flagModel,
				baseURL:        flagModelBaseURL,
				tmpDir:         flagTmpDir,
				allowPaths:     flagAllowPaths,
				pluginCacheDir: flagPluginCacheDir,
				memoryPath:     flagMemoryPath,
				noMemory:       flagNoMemory,
				sessionDBPath:  flagSessionDB,
				noSession:      flagNoSession,
				sessionDBDir:   sessionDir,
				logFile:        flagLogFile,
				logLevel:       flagLogLevel,
				logFormat:      flagLogFormat,
				interactive:    interactive,
				autoApprove:    autoApprove,
				observers:      []runtime.EventObserver{failure},
			})
			if err != nil {
				return err
			}
			defer cleanup()

			// Render the server's authored /destroy runbook as the first message —
			// the same content the TUI's /destroy slash command produces — with any
			// positional args joined into the optional instructions argument (led by
			// the stack's name under --stack), and --yes stays on this side: it
			// answers the agent's user_prompt yes (userPromptToolset); the server has
			// no approval argument.
			prompt, err := renderServerPrompt(ctx, rt, "destroy", absPath, stackInstructions(stack, strings.Join(args, " ")))
			if err != nil {
				return err
			}

			// Both paths start from an empty session and deliver the prompt as
			// the active user turn — the TUI via its first-message mechanism
			// (which echoes and sends it), the exec path via cli.Run's user
			// messages. Seeding the prompt into the session too would double it.
			sess := newSession(autoApprove)
			if interactive {
				return oneShotExit(runTUI(ctx, rt, sess, curator, prompt, true, true, worktreeBranch(wt)), failure)
			}
			return runExecWith(ctx, rt, sess, curator, execConfig{
				autoApprove: autoApprove,
				messages:    []string{prompt},
			})
		},
	}

	cmd.Flags().BoolVar(&autoApprove, "yes", false, "Auto-approve changes without confirmation")
	cmd.Flags().BoolVar(&autoApprove, "auto-approve", false, "Auto-approve changes without confirmation")
	addStackFlag(cmd)

	return cmd
}
