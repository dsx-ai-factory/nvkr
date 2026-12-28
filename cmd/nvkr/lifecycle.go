// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualification"
	"github.com/urfave/cli/v2"
)

func lifecycleInputFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: "definition", Required: true, Usage: "Definition YAML"},
		&cli.StringFlag{Name: "environment", Required: true, Usage: "independently selected Environment YAML"},
	}
}

// rejectUnusedArguments refuses positional arguments on a flag-only command,
// so a filename that is never read cannot look as if it was checked.
func rejectUnusedArguments(c *cli.Context, inputFlag string) error {
	if !c.Args().Present() {
		return nil
	}
	command := strings.TrimPrefix(c.Command.HelpName, c.App.Name+" ")
	if inputFlag == "" {
		return e.New(e.CodeUsage, "%s accepts flags only; unexpected argument %q", command, c.Args().First())
	}
	return e.New(e.CodeUsage, "%s accepts flags only; unexpected argument %q (its input is read only from --%s)", command, c.Args().First(), inputFlag)
}

func cmdDefinition() *cli.Command {
	return &cli.Command{Name: "definition", Usage: "start, validate, inspect and pin authored product definitions", Subcommands: []*cli.Command{
		definitionInitCommand(),
		{Name: "validate", Usage: "validate a Definition or composite Definition and print its exact identity", Flags: append(commandPresentationFlags(), &cli.StringFlag{Name: "definition", Required: true, Usage: "Definition or composite Definition YAML"}), Action: func(c *cli.Context) error {
			if err := rejectUnusedArguments(c, "definition"); err != nil {
				return err
			}
			view, err := selectCommandPresentation(c)
			if err != nil {
				return err
			}
			input, err := lifecycle.LoadDefinitionInput(c.Context, c.String("definition"))
			if err != nil {
				return showCommandResult(c, view, commandDisplay{Title: "Definition", Note: "Definition admission failed."}, err)
			}
			if view.tui {
				return showCommandResult(c, view, definitionDisplay(input.Definition, input.Digest), nil)
			}
			if input.Composition != nil {
				fmt.Printf("composite definition: %s\ndigest: %s\nmembers: %d\noutputs: %d\n", input.Definition.Metadata.Name, input.Digest, len(input.Composition.Members()), len(input.Definition.Outputs))
				return nil
			}
			fmt.Printf("definition: %s\ndigest: %s\noutputs: %d\n", input.Definition.Metadata.Name, input.Digest, len(input.Definition.Outputs))
			return nil
		}},
		{Name: "inspect", Usage: "emit the validated Definition, or a composite's description, as canonical JSON", Flags: append(commandPresentationFlags(), &cli.StringFlag{Name: "definition", Required: true, Usage: "Definition or composite Definition YAML"}), Action: func(c *cli.Context) error {
			if err := rejectUnusedArguments(c, "definition"); err != nil {
				return err
			}
			view, err := selectCommandPresentation(c)
			if err != nil {
				return err
			}
			input, err := lifecycle.LoadDefinitionInput(c.Context, c.String("definition"))
			if err != nil {
				return showCommandResult(c, view, commandDisplay{Title: "Definition", Note: "Definition admission failed."}, err)
			}
			if view.tui {
				return showCommandResult(c, view, definitionDisplay(input.Definition, input.Digest), nil)
			}
			var document any = input.Definition
			if input.Composition != nil {
				if document, err = lifecycle.InspectComposite(input); err != nil {
					return err
				}
			}
			raw, err := canonical.Marshal(document)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(append(raw, '\n'))
			return err
		}},
		{Name: "pin", Usage: "recompute a composite Definition's member digests", Flags: append(commandPresentationFlags(),
			&cli.StringFlag{Name: "definition", Required: true, Usage: "composite Definition YAML"},
			&cli.BoolFlag{Name: "check", Usage: "write nothing; fail on member pin drift"}), Action: func(c *cli.Context) error {
			if err := rejectUnusedArguments(c, "definition"); err != nil {
				return err
			}
			view, err := selectCommandPresentation(c)
			if err != nil {
				return err
			}
			report, err := lifecycle.PinDefinition(c.Context, c.String("definition"), c.Bool("check"))
			state := "current"
			if report.Written {
				state = "written"
			}
			display := commandDisplay{Title: "Definition pin", Note: "Member pins only; no execution or release acceptance.", Fields: commandFields("Composite", report.Path, "Pins", state)}
			for _, drift := range report.Drift {
				display.Items = append(display.Items, progress.Item{ID: drift.Name, Name: drift.Name, Kind: "member", State: "drift",
					Fields: commandFields("Pinned", drift.Pinned, "Current", drift.Current)})
			}
			if view.tui {
				return showCommandResult(c, view, display, err)
			}
			for _, drift := range report.Drift {
				fmt.Printf("%s: %s -> %s\n", drift.Name, drift.Pinned, drift.Current)
			}
			if err != nil {
				return showCommandResult(c, view, display, err)
			}
			fmt.Printf("member pins %s: %s\n", state, report.Path)
			return nil
		}},
	}}
}

func cmdRun() *cli.Command {
	return cmdRunWithLocalExecutor(lifecycle.ExecuteLocal)
}

type localLifecycleExecutor func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error)

func cmdRunWithLocalExecutor(executeLocal localLifecycleExecutor) *cli.Command {
	generationFlags := append(append(lifecycleInputFlags(), commandPresentationFlags()...), &cli.StringFlag{Name: "engine", Value: factory.EngineGitHub, Usage: "CI adapter: github, tekton, or gitlab (unsigned; ADR-20 GitLab publication remains proposed)"})
	command := &cli.Command{Name: "run", Usage: "plan, generate, and execute Definition runs", Subcommands: []*cli.Command{
		cmdRunFinalizeGitLab(),
		{Name: "finalize", Hidden: true, Usage: "finalize one generated hosted Run from restored carriers", Flags: append(lifecycleInputFlags(),
			&cli.StringFlag{Name: "plan", Required: true}, &cli.StringFlag{Name: "attempt", Required: true},
			&cli.StringFlag{Name: "workspace", Value: ".nvkr/factory"}, &cli.StringFlag{Name: "out", Value: ".nvkr/run.json"},
			&cli.StringFlag{Name: "handoff", Hidden: true, Usage: "generated qualification handoff output"}), Action: func(c *cli.Context) error {
			var run *lifecycle.Run
			var err error
			if c.IsSet("handoff") {
				run, err = lifecycle.FinalizeGeneratedWithHandoff(c.Context, c.String("definition"), c.String("environment"), c.String("plan"), factoryGeneratorVersion(), c.String("attempt"), c.String("workspace"), c.String("out"), c.String("handoff"))
			} else {
				run, err = lifecycle.FinalizeGenerated(c.Context, c.String("definition"), c.String("environment"), c.String("plan"), factoryGeneratorVersion(), c.String("attempt"), c.String("workspace"), c.String("out"))
			}
			if err != nil {
				return err
			}
			fmt.Printf("hosted Run %s: %s (%d observed outputs)\n", run.Attempt, run.Status, len(run.Observed))
			return nil
		}},
		{Name: "generate-set", Hidden: true, Usage: "regenerate a coordinated maintained bundle inventory", Flags: []cli.Flag{
			&cli.StringFlag{Name: "inventory", Required: true},
			&cli.StringFlag{Name: "group"},
			&cli.StringFlag{Name: "root", Value: "."},
			&cli.StringFlag{Name: "projection-pilot", Hidden: true},
		}, Action: func(c *cli.Context) error {
			if err := rejectUnusedArguments(c, "inventory"); err != nil {
				return err
			}
			if c.IsSet("projection-pilot") {
				var err error
				if c.Context, err = selectProjectionPilot(c.Context, c.String("projection-pilot"), factory.EngineGitHub); err != nil {
					return err
				}
			}
			return qualification.GenerateInventory(c.Context, c.String("inventory"), c.String("group"), factoryGeneratorVersion(), c.String("root"))
		}},
		cmdRunPlan(),
		cmdRunIndex(),
		cmdArtifactTestInputs(),
		cmdRunGraph(),
		cmdRunDiff(),
		cmdRunInspect(),
		cmdRunList(),
		cmdRunCheckArtifacts(),
		cmdRunQualify(),
		cmdQualificationSource(),
		cmdRunQualifyLocal(),
		cmdRunSmokeWorker(),
		{Name: "generate", Usage: "generate and statically validate a hosted CI run", Flags: append(generationFlags,
			&cli.StringFlag{Name: "root", Value: ".", Usage: "repository root receiving generated files"},
			&cli.StringFlag{Name: "qualification-policy", Usage: "also generate hosted qualification from this independent policy"},
			&cli.BoolFlag{Name: "runtime-plan", Aliases: []string{"runtime"}, Usage: "refresh named production Plan data within its reviewed workflow contract"},
			&cli.StringFlag{Name: "source-commit", Usage: "freeze one exact source commit under the authored GitHub runtime source policy (requires --runtime-plan)"},
			&cli.BoolFlag{Name: "check", Usage: "write nothing; fail on generated drift"},
			&cli.StringFlag{Name: "projection-pilot", Hidden: true, Usage: "diagnostic: render through the reference projection plugin over `TRANSPORT` (in-process)"}), Action: func(c *cli.Context) error {
			if err := rejectUnusedArguments(c, ""); err != nil {
				return err
			}
			view, err := selectCommandPresentation(c)
			if err != nil {
				return err
			}
			if err := admitGitLabGenerationFlags(c); err != nil {
				return showCommandResult(c, view, commandDisplay{Title: "Run generation", Note: "Generation failed; no execution or release acceptance."}, err)
			}
			if c.IsSet("projection-pilot") {
				if c.Context, err = selectProjectionPilot(c.Context, c.String("projection-pilot"), c.String("engine")); err != nil {
					return err
				}
			}
			var digest string
			if c.IsSet("source-commit") && !c.Bool("runtime-plan") {
				return e.New(e.CodeUsage, "--source-commit requires --runtime-plan")
			}
			if c.Bool("runtime-plan") && c.IsSet("qualification-policy") {
				return e.New(e.CodeUsage, "runtime Plan preparation does not generate qualification workflows")
			}
			if c.Bool("runtime-plan") && c.IsSet("source-commit") {
				digest, err = lifecycle.GenerateRuntimeSourceFiles(c.Context, c.String("definition"), c.String("environment"), factoryGeneratorVersion(), c.String("engine"), c.String("root"), c.String("source-commit"), c.Bool("check"))
			} else if c.Bool("runtime-plan") {
				digest, err = lifecycle.GenerateRuntimeFiles(c.Context, c.String("definition"), c.String("environment"), factoryGeneratorVersion(), c.String("engine"), c.String("root"), c.Bool("check"))
			} else if c.IsSet("qualification-policy") {
				digest, err = qualification.GenerateFiles(c.Context, c.String("definition"), c.String("environment"), c.String("qualification-policy"), factoryGeneratorVersion(), c.String("engine"), c.String("root"), c.Bool("check"))
			} else {
				digest, err = lifecycle.GenerateFiles(c.Context, c.String("definition"), c.String("environment"), factoryGeneratorVersion(), c.String("engine"), c.String("root"), c.Bool("check"))
			}
			if err != nil {
				return showCommandResult(c, view, commandDisplay{Title: "Run generation", Note: "Generation failed; no execution or release acceptance."}, err)
			}
			notice, err := lifecycle.GenerationNoticeFiles(c.Context, c.String("definition"), c.String("environment"))
			if err != nil {
				return err
			}
			if view.tui {
				state := "written"
				if c.Bool("check") {
					state = "current"
				}
				return showCommandResult(c, view, commandDisplay{Title: "Run generation", Note: strings.TrimSpace("Static generation; no execution or release acceptance. " + notice), Fields: commandFields("Engine", c.String("engine"), "Plan digest", digest, "Files", state)}, nil)
			}
			if notice != "" {
				fmt.Println(notice)
			}
			if c.Bool("check") {
				fmt.Printf("generated run is current: %s\n", digest)
				return nil
			}
			fmt.Printf("generated %s hosted run\nplanDigest: %s\n", c.String("engine"), digest)
			return nil
		}},
		{Name: "local", Usage: "execute a local run; publication remains opt-in", Flags: append([]cli.Flag{
			&cli.StringFlag{Name: "definition", Required: true, Usage: "Definition YAML"},
			&cli.StringFlag{Name: "environment", Usage: "Environment YAML (default: recorded built-in build-only local policy)"},
		},
			&cli.StringFlag{Name: "attempt", Required: true, Usage: "new immutable attempt name"},
			&cli.StringFlag{Name: "attempts-root", Value: ".nvkr/runs", Usage: "parent directory for immutable Run attempts"}, &cli.StringFlag{Name: "runner-source", Value: ".", Usage: "NVKR source checkout used to build execution helpers"},
			&cli.StringFlag{Name: "capture-inputs-root", Usage: "retain compiler inputs beneath this root; definition and environment paths must be repository-relative"},
			&cli.IntFlag{Name: "jobs", Aliases: []string{"j"}, Value: 1, Usage: "maximum concurrent local build jobs"}, &cli.StringFlag{Name: "runtime", Usage: "container executable matching the Environment (default: Environment runtime)"},
			&cli.StringFlag{Name: "go", Value: "go", Usage: "Go executable used to build execution helpers"}, &cli.BoolFlag{Name: "publish", Usage: "publish artifacts after successful local execution"}, &cli.BoolFlag{Name: "dry-run", Usage: "compile and describe the Run without executing producers; input preparation may fetch sources and create temporary Git stores"},
			&cli.BoolFlag{Name: "verbose", Usage: "include exact operation IDs in local build output"},
			&cli.BoolFlag{Name: "native-only", Usage: "run only host-native operations on linux/amd64 or linux/arm64 and record a partial Run; publication, VM builds and disk outputs are unavailable; input preparation may fetch sources and create temporary Git stores"},
			&cli.IntFlag{Name: "build-activity-fd", Hidden: true, Value: -1},
			&cli.StringFlag{Name: "ui", Value: "auto", Usage: "auto, plain, or tui presentation"},
			&cli.BoolFlag{Name: "json", Usage: "emit one safe descriptive local Run result"},
			&cli.BoolFlag{Name: "no-color", Usage: "disable terminal colors (also honors NO_COLOR)"}), Action: func(c *cli.Context) error {
			return runLocalCommand(c, executeLocal)
		}},
	}}
	for _, leaf := range command.Subcommands {
		if leaf.Name == "generate" {
			deprecatedNames(leaf, map[string]string{"--runtime": "--runtime-plan"})
		}
		if leaf.Name == "local" {
			deprecatedNames(jsonOutputFormat(leaf), map[string]string{"--json": "--format json"})
		}
		if leaf.Hidden {
			continue
		}
		switch leaf.Name {
		case "plan", "graph", "diff":
			leaf.Category = "plan"
		case "generate", "local":
			leaf.Category = "execute"
		case "check-artifacts", "qualify", "qualify-local":
			leaf.Category = "evidence"
		case "inspect", "list", "index":
			leaf.Category = "records"
		}
	}
	command.CustomHelpTemplate = stageHelpTemplate("plan", "execute", "evidence", "records")
	return command
}
