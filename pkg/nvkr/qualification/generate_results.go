// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qualification

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/qualificationoutcome"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/resultspublish"
)

// resultsPublish is a render-only admitted description, never publication authority.
type resultsPublish struct{ group, auth string }

func admitResultsPublish(plan *factory.Plan, policy lifecycle.QualificationPolicy) (*resultsPublish, error) {
	if err := plan.Environment.ValidateQualificationResults(factory.EngineGitHub); err != nil {
		return nil, err
	}
	if plan.Environment.QualificationResults == nil {
		return nil, nil
	}
	if policy.Source.Development {
		return nil, e.New(e.CodeEngineCapability, "qualification results do not support development qualification")
	}
	relative, ok := strings.CutPrefix(plan.DefinitionPath, "inputs/definitions/")
	group, _, nested := strings.Cut(relative, "/")
	if !ok || !nested {
		return nil, e.New(e.CodeEngineCapability, "qualification results require a Definition under inputs/definitions/<group>/")
	}
	if err := resultspublish.CheckNames(group, plan.Definition.Metadata.Name); err != nil {
		return nil, err
	}
	pin, ok := plan.Actions["results-auth"]
	if !ok {
		return nil, e.New(e.CodeUnpinnedSource, "qualification results require the catalog results-auth action")
	}
	if err := pin.Validate(); err != nil {
		return nil, err
	}
	if pin.Repo != "google-github-actions/auth" || !strings.HasPrefix(pin.Version, "v3.") {
		return nil, e.New(e.CodeEngineCapability, "qualification results require google-github-actions/auth major 3")
	}
	return &resultsPublish{group: group, auth: pin.Uses()}, nil
}

func resultsSecret(ref string) string {
	return "${{ secrets." + strings.TrimPrefix(ref, "github:") + " }}"
}

// resultsPublishCondition mirrors qualificationoutcome.AdmitEvent and includes a
// status function so a failed/skipped prerequisite does not suppress publishing.
func resultsPublishCondition(policy lifecycle.QualificationPolicy) string {
	return "!cancelled() && github.event_name == 'workflow_run' && github.event.action == 'completed' && " + //nolint:misspell // GitHub status function.
		"github.repository == " + qualificationExpression(policy.Source.Repository) +
		" && github.event.workflow_run.repository.full_name == github.repository && github.event.workflow_run.head_repository.full_name == github.repository" +
		" && github.event.workflow_run.repository.id == github.event.workflow_run.head_repository.id" +
		" && github.event.workflow_run.path == " + qualificationExpression(policy.Source.Workflow) +
		" && github.event.workflow_run.head_branch == " + qualificationExpression(policy.Source.DefaultBranch) +
		" && contains(fromJSON('" + jsonStringList(qualificationoutcome.ProducerEvents()) + "'), github.event.workflow_run.event)" +
		" && contains(fromJSON('" + jsonStringList(qualificationoutcome.ProducerConclusions()) + "'), github.event.workflow_run.conclusion)" +
		" && (github.event.workflow_run.conclusion != 'success' || needs.qualify.result == 'success' || needs.qualify.result == 'failure')"
}

func jsonStringList(values []string) string {
	// These are fixed enum strings owned by qualificationoutcome, not authored input.
	raw, _ := json.Marshal(values) // A string slice cannot fail JSON encoding.
	return string(raw)
}

func resultsPublishJob(out *bytes.Buffer, plan *factory.Plan, policy lifecycle.QualificationPolicy, actions pipeline.GitHubActionRefs, linker string, admitted resultsPublish) {
	target := plan.Environment.QualificationResults
	fmt.Fprintf(out, "  publish-results:\n    name: Publish qualification outcome descriptions\n    needs: [qualify]\n    if: ${{ %s }}\n    runs-on: ubuntu-24.04\n    timeout-minutes: 30\n    environment: %s\n", resultsPublishCondition(policy), qualificationYAML(target.GitHubEnvironment))
	fmt.Fprint(out, "    permissions:\n      contents: read\n      id-token: write\n    steps:\n")
	// Build only the separate SDK-linked helper; no qualifier, registry login,
	// cosign, catalog source access, or producer code is needed here.
	fmt.Fprint(out, "      - name: Admit trusted same-commit workflow\n        timeout-minutes: 1\n        run: |\n          set -euo pipefail\n          test -n \"$GITHUB_SHA\"\n          test \"$GITHUB_WORKFLOW_SHA\" = \"$GITHUB_SHA\"\n")
	fmt.Fprintf(out, "      - name: Check out trusted publisher commit\n        uses: %s # %s\n        with:\n          ref: ${{ github.workflow_sha }}\n          persist-credentials: false\n      - name: Set up pinned Go\n        uses: %s # %s\n        with:\n          go-version-file: .go-version\n          cache: false\n      - name: Build results publisher\n        timeout-minutes: 5\n        env:\n          GOTOOLCHAIN: local\n          CGO_ENABLED: '0'\n        run: go build -trimpath -ldflags %s -o nvkr-results-publish ./cmd/nvkr-results-publish\n", actions.Checkout, plan.Actions["checkout"].Version, actions.SetupGo, plan.Actions["setup-go"].Version, qualificationShell(linker))
	const directory = ".nvkr/results-outcomes"
	fmt.Fprintf(out, "      - name: Download this Run's outcomes from every attempt\n        uses: %s # %s\n        timeout-minutes: 5\n        with:\n          pattern: %s${{ github.run_id }}-*\n          path: %s\n          merge-multiple: false\n", actions.Download, plan.Actions["download-artifact"].Version, qualificationoutcome.ArtifactPrefix, directory)
	selection := " --outcomes " + qualificationShell(directory) + " --event \"$GITHUB_EVENT_PATH\" --source-workflow " + qualificationShell(policy.Source.Workflow) + " --source-branch " + qualificationShell(policy.Source.DefaultBranch) + " --qualify-workflow " + qualificationShell(policy.QualificationWorkflow) + " --qualify-result \"$QUALIFY_RESULT\" --qualify-attempt \"$QUALIFY_ATTEMPT\" --outcome-written \"$OUTCOME_WRITTEN\""
	const builtFile = directory + "/built/outcome-${GITHUB_RUN_ATTEMPT}.json"
	fmt.Fprint(out, "      - name: Select outcomes before requesting store credentials\n        id: select\n        timeout-minutes: 3\n")
	resultsReportEnvironment(out)
	fmt.Fprintf(out, "        run: |\n          set -euo pipefail\n          ./nvkr-results-publish select%s --write \"%s\" >> \"$GITHUB_OUTPUT\"\n", selection, builtFile)
	fmt.Fprintf(out, "      - name: Retain the built outcome before publishing\n        if: ${{ steps.select.outputs.built == 'true' }}\n        uses: %s # %s\n        timeout-minutes: 5\n        with:\n          name: %s${{ github.run_id }}-${{ github.run_attempt }}-built\n          path: %s/built/%s\n          include-hidden-files: true\n          if-no-files-found: error\n          retention-days: %d\n", actions.Upload, plan.Actions["upload-artifact"].Version, qualificationoutcome.ArtifactPrefix, directory, qualificationoutcome.FileName("${{ github.run_attempt }}"), plan.GitHubArtifactRetentionDays())
	fmt.Fprintf(out, "      - name: Admit results store configuration\n        timeout-minutes: 1\n        env:\n          NVKR_RESULTS_BUCKET: %s\n          NVKR_RESULTS_IDENTITY_PROVIDER: %s\n          NVKR_RESULTS_SERVICE_ACCOUNT: %s\n        run: |\n          set -euo pipefail\n          if [ -z \"$NVKR_RESULTS_BUCKET\" ] || [ -z \"$NVKR_RESULTS_IDENTITY_PROVIDER\" ] || [ -z \"$NVKR_RESULTS_SERVICE_ACCOUNT\" ]; then\n            printf '%%s\\n' 'nvkr-results-publish: [NVKR-E-USAGE] results store configuration is missing. Qualification verdict unaffected.' >&2\n            exit 2\n          fi\n", resultsSecret(target.BucketRef), resultsSecret(target.WorkloadIdentityProviderRef), resultsSecret(target.ServiceAccountRef))
	fmt.Fprintf(out, "      - name: Authenticate the results store with short-lived OIDC\n        id: results-auth\n        uses: %s # %s\n        timeout-minutes: 2\n        with:\n          workload_identity_provider: %s\n          service_account: %s\n          create_credentials_file: true\n          export_environment_variables: false\n          cleanup_credentials: true\n", admitted.auth, plan.Actions["results-auth"].Version, resultsSecret(target.WorkloadIdentityProviderRef), resultsSecret(target.ServiceAccountRef))
	// The pinned auth post action discovers its cleanup target only through this
	// variable. Export just that path, without exporting derived project names.
	out.WriteString("      - name: Register the credential file for post-job cleanup\n        if: ${{ always() && steps.results-auth.outputs.credentials_file_path != '' }}\n        timeout-minutes: 1\n        env:\n          CREDENTIALS_FILE: ${{ steps.results-auth.outputs.credentials_file_path }}\n        run: |\n          set -euo pipefail\n          printf 'GOOGLE_GHA_CREDS_PATH=%s\\n' \"$CREDENTIALS_FILE\" >> \"$GITHUB_ENV\"\n")
	fmt.Fprint(out, "      - name: Publish the selected outcome records\n        timeout-minutes: 5\n")
	resultsReportEnvironment(out)
	fmt.Fprintf(out, "          NVKR_RESULTS_BUCKET: %s\n          GOOGLE_APPLICATION_CREDENTIALS: ${{ steps.results-auth.outputs.credentials_file_path }}\n        run: |\n          set -euo pipefail\n          exec ./nvkr-results-publish publish%s --group %s --definition %s\n", resultsSecret(target.BucketRef), selection, qualificationShell(admitted.group), qualificationShell(plan.Definition.Metadata.Name))
}

func resultsReportEnvironment(out *bytes.Buffer) {
	fmt.Fprint(out, "        env:\n          QUALIFY_RESULT: ${{ needs.qualify.result }}\n          QUALIFY_ATTEMPT: ${{ needs.qualify.outputs.outcome-attempt }}\n          OUTCOME_WRITTEN: ${{ needs.qualify.outputs.outcome-written }}\n")
}
