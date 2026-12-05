// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/progress"
	"github.com/urfave/cli/v2"
)

func cmdCatalog() *cli.Command {
	command := &cli.Command{
		Name:  "catalog",
		Usage: "inspect and validate a catalog",
		Subcommands: []*cli.Command{
			cmdCatalogInventory("find"),
			cmdCatalogInventory("index"),
			{
				Name:      "source-pin",
				Usage:     "print one validated source pin as JSON",
				ArgsUsage: "<source>",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "path to the catalog directory"},
					// The workflow exception can retire after NVKE includes
					// https://github.com/dsx-ai-factory/nvke/pull/2419; public projection
					// removal still follows ADR-17's compatibility window.
					&cli.BoolFlag{Name: "components", Usage: "include source-built fetch consumers of this source in the base registry"},
				},
				Action: func(c *cli.Context) error {
					view, err := selectCommandPresentation(c)
					if err != nil {
						return err
					}
					if c.Args().Len() != 1 {
						return showCommandResult(c, view, catalogCommandDisplay("Catalog source pin"), e.New(e.CodeUsage, "catalog source-pin requires exactly one source name"))
					}
					return inspectCatalogSource(c, c.Args().First(), view)
				},
			},
			{
				Name:  "digest",
				Usage: "print the exact resolved catalog snapshot digest used to pin an ordered component overlay",
				Flags: []cli.Flag{&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "path to the catalog directory"}},
				Action: func(c *cli.Context) error {
					if err := rejectUnusedArguments(c, "catalog"); err != nil {
						return err
					}
					view, err := selectCommandPresentation(c)
					if err != nil {
						return err
					}
					display := catalogCommandDisplay("Catalog snapshot digest")
					cat, err := catalog.LoadContext(c.Context, providerFor(c))
					if err != nil {
						return showCommandResult(c, view, display, err)
					}
					digest, err := cat.SnapshotDigest()
					if err != nil {
						return showCommandResult(c, view, display, err)
					}
					if view.tui {
						display.Fields = []progress.Field{{Label: "Catalog", Value: cat.Metadata.Name}, {Label: "Snapshot digest", Value: digest}}
						return showCommandResult(c, view, display, nil)
					}
					fmt.Println(digest)
					return nil
				},
			},
			{
				Name:  "validate",
				Usage: "load and fail-closed-validate a catalog",
				Flags: []cli.Flag{&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "path to the catalog directory"}},
				Action: func(c *cli.Context) error {
					if err := rejectUnusedArguments(c, "catalog"); err != nil {
						return err
					}
					view, err := selectCommandPresentation(c)
					if err != nil {
						return err
					}
					cat, err := catalog.LoadContext(c.Context, providerFor(c))
					if err != nil {
						return showCommandResult(c, view, catalogCommandDisplay("Catalog validation"), err)
					}
					if view.tui {
						return showCommandResult(c, view, catalogComponentsDisplay(cat, "Catalog validation", nil), nil)
					}
					fmt.Printf("ok: %s — %d component(s)\n", cat.Metadata.Name, len(cat.Components))
					return nil
				},
			},
			{
				Name:  "list",
				Usage: "list components in a catalog or catalog root, optionally filtered by platform and output type",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "path to the catalog directory"},
					&singleSelectorFlag{StringFlag: &cli.StringFlag{Name: "platform", Usage: "only components declaring this exact platform (for example linux/arm64)"}},
					&singleSelectorFlag{StringFlag: &cli.StringFlag{Name: "output-type", Usage: "only components with this exact output type (for example host-package)"}},
					&cli.StringFlag{Name: "format", Value: "text", Usage: "text or json"},
				},
				Action: func(c *cli.Context) error {
					if err := rejectUnusedArguments(c, "catalog"); err != nil {
						return err
					}
					format := c.String("format")
					if format != "text" && format != "json" {
						return e.New(e.CodeUsage, "--format must be text or json, got %q", format)
					}
					platform, err := catalogListSelector(c, "platform")
					if err != nil {
						return err
					}
					outputType, err := catalogListSelector(c, "output-type")
					if err != nil {
						return err
					}
					if err := catalog.ValidateSelectors(platform, outputType); err != nil {
						return err
					}
					if _, err := os.Lstat(filepath.Join(c.String("catalog"), catalog.RegistryFile)); os.IsNotExist(err) {
						return presentCatalogInventory(c, "", platform, outputType)
					}
					view, err := selectCommandPresentation(c)
					if err != nil {
						return err
					}
					cat, err := catalog.LoadContext(c.Context, providerFor(c))
					if err != nil {
						return showCommandResult(c, view, catalogCommandDisplay("Catalog components"), err)
					}
					found, err := cat.Discover(platform, outputType)
					if err != nil {
						return err
					}
					if (platform != "" || outputType != "") && len(found) == 0 {
						noMatch := e.New(e.CodeNoMatch, "no component in catalog %q matches %s", cat.Metadata.Name, catalogListCriteria(platform, outputType))
						return showCommandResult(c, view, catalogCommandDisplay("Catalog components"), noMatch)
					}
					if format == "json" {
						encoder := json.NewEncoder(os.Stdout)
						encoder.SetIndent("", "  ")
						return encoder.Encode(found)
					}
					listed := *cat
					listed.Components = make(map[string]catalog.Component, len(found))
					modes := make(map[string]string, len(found))
					for _, d := range found {
						listed.Components[d.Name] = cat.Components[d.Name]
						modes[d.Name] = d.ProducerMode
					}
					if view.tui {
						display := catalogComponentsDisplay(&listed, "Catalog components", modes)
						if platform != "" || outputType != "" {
							display.Fields = append(display.Fields, progress.Field{Label: "Filter", Value: catalogListCriteria(platform, outputType)},
								progress.Field{Label: "Catalog total", Value: strconv.Itoa(len(cat.Components))})
						}
						return showCommandResult(c, view, display, nil)
					}
					fmt.Printf("catalog: %s\n\n", cat.Metadata.Name)
					fmt.Printf("components:\n")
					names := make([]string, 0, len(found))
					for _, d := range found {
						names = append(names, d.Name)
					}
					tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
					for _, n := range names {
						fmt.Fprintf(tw, "  %s\t%s\n", n, cat.Components[n].String())
					}
					tw.Flush()
					return nil
				},
			},
			{
				Name:      "inspect",
				Aliases:   []string{"show"},
				Usage:     "inspect a validated component and its material closure, or a source pin with --source",
				ArgsUsage: "[component]",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "path to the catalog directory"},
					&cli.StringFlag{Name: "source", Usage: "inspect this source pin instead of a component; plain output is JSON (use --format json for machine output)"},
					&cli.BoolFlag{Name: "components", Usage: "with --source, include source-built fetch consumers in the base registry"},
					&cli.StringFlag{Name: "format", Value: "text", Usage: "plain encoding: text or json for components, json for --source"},
				},
				Action: func(c *cli.Context) error {
					view, err := selectCommandPresentation(c)
					if err != nil {
						return err
					}
					display := catalogCommandDisplay("Catalog component")
					if c.IsSet("source") {
						display = catalogCommandDisplay("Catalog source pin")
						switch {
						case strings.TrimSpace(c.String("source")) == "":
							return showCommandResult(c, view, display, e.New(e.CodeUsage, "--source requires a nonempty source name"))
						case c.Args().Present():
							return showCommandResult(c, view, display, e.New(e.CodeUsage, "--source cannot be combined with a component argument"))
						case c.IsSet("format") && c.String("format") != "json":
							return showCommandResult(c, view, display, e.New(e.CodeUsage, "--source supports only --format json"))
						}
						return inspectCatalogSource(c, c.String("source"), view)
					}
					if c.IsSet("components") {
						return showCommandResult(c, view, display, e.New(e.CodeUsage, "--components requires --source"))
					}

					if c.Args().Len() != 1 {
						return showCommandResult(c, view, display, e.New(e.CodeUsage, "catalog inspect requires exactly one component name"))
					}
					if format := c.String("format"); format != "text" && format != "json" {
						return showCommandResult(c, view, display, e.New(e.CodeUsage, "unknown component description format %q (use text or json)", format))
					}
					cat, err := catalog.LoadContext(c.Context, providerFor(c))
					if err != nil {
						return showCommandResult(c, view, display, err)
					}
					description, err := cat.Describe(c.Args().First())
					if err != nil {
						return showCommandResult(c, view, display, err)
					}
					if view.tui {
						return showCommandResult(c, view, catalogComponentDescriptionDisplay(description), nil)
					}
					raw, err := description.Render(c.String("format"))
					if err != nil {
						return err
					}
					_, err = commandOutput(c).Write(raw)
					return err
				},
			},
			{
				Name:      "pin",
				Usage:     "resolve a source release or exact Git commit to pins, then write the lock",
				ArgsUsage: "<source>",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "tag", Usage: "tag to pin (default: newest matching the source constraint)"},
					&cli.StringFlag{Name: "commit", Usage: "full Git source commit to pin without a release-tag claim; incompatible with --tag"},
					&cli.BoolFlag{Name: "check", Usage: "resolve and show the complete pin update without writing"},
					&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "on-disk catalog directory to update"},
					&cli.StringFlag{Name: "runtime", Value: "docker", Usage: "legacy default-only option (docker); image pins use anonymous HTTPS"},
					&cli.DurationFlag{Name: "timeout", Value: 5 * time.Minute, Usage: "maximum duration for upstream git/container resolution"},
				},
				Action: func(c *cli.Context) error { return pinSources(c, false) },
			},
			{
				Name:        "bump",
				Usage:       "pin the newest constraint-matching source releases, including declared tool assets",
				Description: "Family bump is supported only on a checkout the operator exclusively owns, with no uncoordinated writers during the run.",
				ArgsUsage:   "[source...]",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "all", Usage: "with --catalog, bump every source in that catalog; with a family name and no --catalog, coordinate its declared catalogs"},
					&cli.BoolFlag{Name: "check", Usage: "dry-run: print the lockfile diff, write nothing (ADR-22 §4)"},
					&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Usage: "on-disk catalog directory for single-catalog bump"},
					&cli.StringFlag{Name: "maintenance-policy", Aliases: []string{"family-config"}, Value: "inputs/policies/nvke-catalog-maintenance.yaml", Usage: "reviewed family maintenance policy (family mode only)"},
					&cli.StringFlag{Name: "runtime", Value: "docker", Usage: "legacy default-only option (docker); image pins use anonymous HTTPS"},
					&cli.DurationFlag{Name: "timeout", Value: 5 * time.Minute, Usage: "maximum duration for upstream git/container resolution"},
				},
				Action: func(c *cli.Context) error {
					if !c.IsSet("catalog") && c.Bool("all") && c.Args().Len() == 1 {
						return bumpCatalogFamily(c)
					}
					if c.String("catalog") == "" {
						return e.New(e.CodeUsage, "bump requires --catalog, or --all followed by one declared family name")
					}
					if c.IsSet("maintenance-policy") {
						return e.New(e.CodeUsage, "--maintenance-policy requires family mode without --catalog")
					}
					return pinSources(c, true)
				},
			},
			{
				Name:      "pin-artifacts",
				Usage:     "resolve prebuilt component digests (per arch) and write them to the lock's artifacts section",
				ArgsUsage: "[component...]",
				Flags: []cli.Flag{
					&cli.BoolFlag{Name: "all", Usage: "pin every prebuilt component"},
					&cli.StringSliceFlag{Name: "platform", Usage: "exact declared platforms to pin, for example linux/amd64; repeat for more"},
					&cli.StringSliceFlag{Name: "arch", Usage: "optional exact declared architecture set to pin"},
					&cli.StringFlag{Name: "catalog", Aliases: []string{"data", "dir"}, Required: true, Usage: "on-disk catalog directory to update"},
					&cli.StringFlag{Name: "runtime", Aliases: []string{"docker"}, Value: "docker", Usage: "legacy default-only option (docker); image pins use anonymous HTTPS"},
					&cli.DurationFlag{Name: "timeout", Value: 5 * time.Minute, Usage: "maximum duration for artifact digest resolution"},
				},
				Action: pinArtifacts,
			},
			{
				Name:      "pin-export-file",
				Usage:     "pin one consumer-owned export file in the catalog lock",
				ArgsUsage: "<name>",
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "catalog", Usage: "catalog directory to update"},
					&cli.StringFlag{Name: "source", Usage: "declared source key"},
					&cli.StringFlag{Name: "commit", Usage: "full Git commit"},
					&cli.StringFlag{Name: "path", Usage: "repository-relative file path"},
					&cli.StringFlag{Name: "dialect", Usage: "schema dialect URI"},
					&cli.BoolFlag{Name: "check", Usage: "resolve without writing"},
					&cli.DurationFlag{Name: "timeout", Value: 5 * time.Minute, Usage: "maximum resolution duration"},
				},
				Action: func(c *cli.Context) error {
					if c.Args().Len() != 1 {
						return e.New(e.CodeUsage, "pin-export-file requires flags before exactly one NAME")
					}
					for _, flag := range []string{"catalog", "source", "commit", "path"} {
						if strings.TrimSpace(c.String(flag)) == "" {
							return e.New(e.CodeUsage, "pin-export-file requires --%s before NAME", flag)
						}
					}
					view, err := selectCommandPresentation(c)
					if err != nil {
						return err
					}
					ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
					defer cancel()
					pin, changed, err := catalog.UpdateExportFilePin(ctx, catalog.ExportFilePinRequest{Directory: c.String("catalog"), Name: c.Args().First(), Source: c.String("source"), Commit: c.String("commit"), Path: c.String("path"), Dialect: c.String("dialect"), Check: c.Bool("check")})
					if view.tui {
						display := catalogCommandDisplay("Export file pin")
						display.Fields = []progress.Field{{Label: "Name", Value: c.Args().First()}, {Label: "SHA-256", Value: pin.SHA256}, {Label: "Changed", Value: strconv.FormatBool(changed)}}
						return showCommandResult(c, view, display, err)
					}
					if err != nil {
						return err
					}
					if _, err := fmt.Fprintf(commandOutput(c), "%s: %s (changed: %t)\n", c.Args().First(), pin.SHA256, changed); err != nil {
						return e.Wrap(e.CodeInvalidCatalog, err, "write export pin result")
					}
					return nil
				},
			},
			cmdCatalogRefresh(),
			cmdCatalogRegenerateOverlays(),
			cmdCatalogUpdateCI(),
		},
	}
	for _, leaf := range command.Subcommands {
		notices := make(map[string]string)
		for _, flag := range leaf.Flags {
			if flag.Names()[0] == "catalog" {
				for _, name := range flag.Names()[1:] {
					if name == "data" || name == "dir" {
						notices["--"+name] = "--catalog"
					}
				}
			}
			if flag.Names()[0] == "runtime" {
				notices["--runtime"] = "the default registry transport (omit --runtime)"
			}
		}
		if leaf.Name != "refresh" && leaf.Name != "update-ci" && leaf.Name != "regenerate-overlays" {
			leaf.Flags = append(leaf.Flags, commandPresentationFlags()...)
		}
		if leaf.Name == "pin-artifacts" {
			notices["--arch"] = "--platform os/arch"
		}
		if leaf.Name == "bump" {
			notices["--family-config"] = "--maintenance-policy"
		}
		if len(notices) != 0 {
			deprecatedNames(leaf, notices)
		}
	}
	for _, leaf := range command.Subcommands {
		switch leaf.Name {
		case "inspect":
			deprecatedNames(leaf, map[string]string{"show": "inspect"})
			leaf.Category = "read"
		case "source-pin":
			leaf.Hidden = true
			deprecatedNames(leaf, map[string]string{"source-pin": "inspect --catalog <dir> --source <source>"})
			configureRequiredFlags(leaf)
		case "pin", "pin-artifacts", "pin-export-file", "bump":
			leaf.Category = "pin"
		case "refresh", "regenerate-overlays", "update-ci":
			leaf.Category = "maintain"
		default:
			leaf.Category = "read"
		}
	}
	command.CustomHelpTemplate = stageHelpTemplate("read", "pin", "maintain")
	return command
}

// pinSources maps command flags and presents the catalog-owned update result.
func pinSources(c *cli.Context, bump bool) error {
	view, err := selectCommandPresentation(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
	defer cancel()
	update, err := catalog.UpdateSourcePins(ctx, catalog.SourcePinRequest{
		Directory: c.String("catalog"), Sources: c.Args().Slice(), Tag: c.String("tag"), Commit: c.String("commit"),
		Bump: bump, All: c.Bool("all"), Check: c.Bool("check"), Runtime: c.String("runtime"),
	})
	if view.tui {
		return showCommandResult(c, view, catalogSourceUpdateDisplay(update, c.Bool("check"), err), err)
	}
	for _, change := range update.Pins {
		if !change.Changed {
			fmt.Printf("  %s: already at %s (%s)\n", change.Name, change.After.Tag, change.After.Commit[:12])
		} else {
			fmt.Printf("  %s: %s -> %s (%s, epoch %d)\n", change.Name, orNone(change.Before.Tag), change.After.Tag, change.After.Commit[:12], change.After.SourceDateEpoch)
		}
	}
	var coded *e.Error
	for _, change := range update.Artifacts {
		if !change.Changed {
			fmt.Printf("  artifact %s: already at %s (derived from %s)\n", change.Name, change.After.Tag, change.After.DerivedFrom)
			continue
		}
		fmt.Printf("  artifact %s: %s -> %s (derived from %s)\n", change.Name, orNone(change.Before.Tag), change.After.Tag, change.After.DerivedFrom)
		arches := make([]string, 0, len(change.After.Digests))
		for arch := range change.After.Digests {
			arches = append(arches, arch)
		}
		sort.Strings(arches)
		for _, arch := range arches {
			fmt.Printf("    %s: %s -> %s\n", arch, orNone(change.Before.Digests[arch]), change.After.Digests[arch])
		}
	}
	if errors.As(err, &coded) && coded.Code == e.CodeDiff {
		fmt.Printf("(dry-run) %d pin(s) would change in %s/%s\n", update.Changed, c.String("catalog"), catalog.LockFile)
	}
	if err != nil {
		return err
	}
	if update.Changed == 0 {
		fmt.Println("no changes")
	} else {
		fmt.Printf("wrote %d pin(s) to %s/%s\n", update.Changed, c.String("catalog"), catalog.LockFile)
	}
	return nil
}

func pinArtifacts(c *cli.Context) error {
	architectures, err := artifactPinArchitectures(c)
	if err != nil {
		return err
	}
	view, err := selectCommandPresentation(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c.Context, c.Duration("timeout"))
	defer cancel()
	update, err := catalog.UpdateArtifactPins(ctx, catalog.ArtifactPinRequest{
		Directory: c.String("catalog"), Components: c.Args().Slice(), All: c.Bool("all"),
		Architectures: architectures, Runtime: c.String("runtime"),
	})
	if view.tui {
		display := catalogCommandDisplay("Catalog artifact pin update")
		display.Fields = []progress.Field{{Label: "Changed pins", Value: strconv.Itoa(update.Changed)}, {Label: "Write result", Value: catalogUpdateState(false, update.Changed != 0, err)}}
		for _, change := range update.Pins {
			display.Items = append(display.Items, artifactPinItem(change, false, err))
		}
		return showCommandResult(c, view, display, err)
	}
	for _, change := range update.Pins {
		if !change.Changed {
			fmt.Printf("  %s: already pinned (%s, %d arch)\n", change.Name, change.After.Tag, len(change.After.Digests))
		} else {
			fmt.Printf("  %s: pinned %d arch digest(s) @ %s\n", change.Name, len(change.After.Digests), change.After.Tag)
		}
	}
	if err != nil {
		return err
	}
	if update.Changed == 0 {
		fmt.Println("no changes")
	} else {
		fmt.Printf("wrote artifact pin(s) to %s/%s\n", c.String("catalog"), catalog.LockFile)
	}
	return nil
}

func catalogCommandDisplay(title string) commandDisplay {
	return commandDisplay{Title: title, Note: "Catalog metadata and maintenance only; producer execution and release verification are separate."}
}

func sourcePinFields(pin catalog.Pin) []progress.Field {
	return []progress.Field{{Label: "Commit", Value: pin.Commit}, {Label: "Tree hash", Value: pin.TreeHash}, {Label: "Source epoch", Value: strconv.FormatInt(pin.SourceDateEpoch, 10)}}
}

// catalogListSelector admits an explicitly supplied scalar selector.
func catalogListSelector(c *cli.Context, name string) (string, error) {
	value := c.String(name)
	if c.IsSet(name) && value == "" {
		return "", e.New(e.CodeUsage, "--%s requires a value", name)
	}
	return value, nil
}

func catalogListCriteria(platform, outputType string) string {
	var criteria []string
	if platform != "" {
		criteria = append(criteria, "--platform "+platform)
	}
	if outputType != "" {
		criteria = append(criteria, "--output-type "+outputType)
	}
	return strings.Join(criteria, " ")
}

// catalogComponentsDisplay shows each component; modes, when given, names the
// producer mode Discover assigned so the TUI agrees with the JSON output.
func catalogComponentsDisplay(loaded *catalog.Catalog, title string, modes map[string]string) commandDisplay {
	display := catalogCommandDisplay(title)
	display.Fields = []progress.Field{{Label: "Catalog", Value: loaded.Metadata.Name}, {Label: "Components", Value: strconv.Itoa(len(loaded.Components))}}
	names := make([]string, 0, len(loaded.Components))
	for name := range loaded.Components {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		component := loaded.Components[name]
		mode := "excluded"
		if component.FromSource {
			mode = "source"
		} else if component.Prebuilt != nil {
			mode = "prebuilt"
		}
		if discovered, ok := modes[name]; ok {
			mode = discovered
		}
		display.Items = append(display.Items, progress.Item{ID: name, Name: name, Kind: component.OutputType, State: "declared", Fields: []progress.Field{
			{Label: "Producer mode", Value: mode}, {Label: "Builder", Value: component.BuilderType}, {Label: "Platforms", Value: strings.Join(component.Platforms, ", ")},
		}})
	}
	return display
}

// catalogComponentDescriptionDisplay presents the catalog-owned description:
// the component's pins as fields, and each closure member as an item naming
// the bindings that need it.
func catalogComponentDescriptionDisplay(description catalog.ComponentDescription) commandDisplay {
	display := catalogCommandDisplay("Catalog component")
	display.Note = "Declarations only; platforms are not a claim that this host can execute them. Producer execution and release verification are separate."
	for _, field := range description.Fields() {
		display.Fields = append(display.Fields, progress.Field{Label: strings.ToUpper(field.Label[:1]) + field.Label[1:], Value: field.Value})
	}
	display.Fields = append(display.Fields, progress.Field{Label: "Material closure", Value: strconv.Itoa(len(description.Closure))})
	for _, name := range description.Closure {
		item := progress.Item{ID: name, Name: name, Kind: "material", State: "declared"}
		for _, edge := range description.Edges {
			if edge.Component == name {
				item.Fields = append(item.Fields, progress.Field{Label: "Needed by", Value: edge.Consumer + " as " + edge.Binding})
			}
		}
		display.Items = append(display.Items, item)
	}
	return display
}

// catalogUpdateState distinguishes check-only proposals from confirmed writes.
// Any failure other than the owner's check-mode diff leaves writes unconfirmed.
func catalogUpdateState(check, changed bool, ownerErr error) string {
	if ownerErr != nil && !(check && runErrorCode(ownerErr) == e.CodeDiff) {
		return "resolution description; write outcome unconfirmed"
	}
	if !changed {
		return "unchanged"
	}
	if check {
		return "proposed; no write requested"
	}
	return "written"
}

func catalogSourceUpdateDisplay(update catalog.SourcePinUpdate, check bool, ownerErr error) commandDisplay {
	display := catalogCommandDisplay("Catalog source pin update")
	if check {
		display.Note = "Check requested; pin changes are proposals and no lock write was requested. Producer execution and release verification are separate."
	}
	display.Fields = []progress.Field{{Label: "Changed pins", Value: strconv.Itoa(update.Changed)}, {Label: "Write result", Value: catalogUpdateState(check, update.Changed != 0, ownerErr)}}
	for _, change := range update.Pins {
		fields := []progress.Field{{Label: "Write result", Value: catalogUpdateState(check, change.Changed, ownerErr)}, {Label: "Previous commit", Value: change.Before.Commit}, {Label: "Previous tree hash", Value: change.Before.TreeHash}}
		fields = append(fields, sourcePinFields(change.After)...)
		display.Items = append(display.Items, progress.Item{ID: "source/" + change.Name, Name: change.Name, Kind: "source pin", State: catalogPinItemState(check, change.Changed, ownerErr), Fields: fields})
	}
	for _, change := range update.Artifacts {
		display.Items = append(display.Items, artifactPinItem(change, check, ownerErr))
	}
	return display
}

func artifactPinItem(change catalog.ArtifactPinChange, check bool, ownerErr error) progress.Item {
	item := progress.Item{ID: "artifact/" + change.Name, Name: change.Name, Kind: "artifact pin", State: catalogPinItemState(check, change.Changed, ownerErr), Fields: []progress.Field{{Label: "Write result", Value: catalogUpdateState(check, change.Changed, ownerErr)}}}
	if change.After.ImageParentDigest != "" {
		item.Fields = append(item.Fields, progress.Field{Label: "Previous image parent digest", Value: change.Before.ImageParentDigest}, progress.Field{Label: "Image parent digest", Value: change.After.ImageParentDigest})
	}
	arches := make([]string, 0, len(change.After.Digests))
	for arch := range change.After.Digests {
		arches = append(arches, arch)
	}
	sort.Strings(arches)
	for _, arch := range arches {
		item.Fields = append(item.Fields, progress.Field{Label: arch + " previous digest", Value: change.Before.Digests[arch]}, progress.Field{Label: arch + " digest", Value: change.After.Digests[arch]})
	}
	return item
}

func catalogPinItemState(check, changed bool, ownerErr error) string {
	if ownerErr != nil && !(check && runErrorCode(ownerErr) == e.CodeDiff) {
		return "resolved"
	}
	if changed {
		return "changed"
	}
	return "unchanged"
}

func inspectCatalogSource(c *cli.Context, source string, view runPresentation) error {
	display := catalogCommandDisplay("Catalog source pin")
	loaded, err := catalog.LoadContext(c.Context, providerFor(c))
	if err != nil {
		return showCommandResult(c, view, display, err)
	}
	pin, err := loaded.SourcePin(source)
	if err != nil {
		return showCommandResult(c, view, display, err)
	}
	var components []string
	var projectedComponents *[]string
	if c.Bool("components") {
		components, err = loaded.SourceComponents(source)
		if err != nil {
			return showCommandResult(c, view, display, err)
		}
		projectedComponents = &components
	}
	if view.tui {
		display.Items = []progress.Item{{ID: source, Name: source, Kind: "source pin", State: "recorded", Fields: sourcePinFields(pin)}}
		if c.Bool("components") {
			display.Fields = append(display.Fields, progress.Field{Label: "Components", Value: strings.Join(components, ", ")})
		}
		return showCommandResult(c, view, display, nil)
	}
	return json.NewEncoder(commandOutput(c)).Encode(struct {
		Commit     string    `json:"commit"`
		TreeHash   string    `json:"treeHash"`
		Components *[]string `json:"components,omitempty"`
	}{Commit: pin.Commit, TreeHash: pin.TreeHash, Components: projectedComponents})
}
