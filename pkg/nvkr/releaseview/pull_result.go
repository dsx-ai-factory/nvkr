// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package releaseview

const PullResultSchemaVersion = "nvkr.dev/release-pull-result/v1"

// PullResult is a detached presentation of delivery.PulledOutput. It
// copies only explicitly chosen public fields, so private or future delivery
// fields never reach a script. It is diagnostic data, not a signature, policy or
// release-acceptance receipt, and it is never written to disk.
type PullResult struct {
	SchemaVersion     string                `json:"schemaVersion"`
	Reference         string                `json:"reference"`
	Output            PullOutput            `json:"output"`
	Destination       string                `json:"destination"`
	Payload           string                `json:"payload"`
	Files             []PullFile            `json:"files"`
	InspectionDetails PullInspectionDetails `json:"inspectionDetails"`
}

type PullOutput struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Digest      string `json:"digest"`
	BuildDigest string `json:"buildDigest"`
	// OS and Arch use release browse's flat names for a native artifact.
	OS   string `json:"os,omitempty"`
	Arch string `json:"arch,omitempty"`
	// ImageIndex mirrors release browse: an aggregate image lists every
	// platform it declares under imageIndex.requiredPlatforms.
	ImageIndex      *PullImageIndex      `json:"imageIndex,omitempty"`
	ExecutableIndex *PullExecutableIndex `json:"executableIndex,omitempty"`
}

type PullExecutableIndex struct {
	RequiredPlatforms []string `json:"requiredPlatforms"`
}

type PullImageIndex struct {
	RequiredPlatforms []string `json:"requiredPlatforms"`
}

type PullFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// PullInspectionDetails states what the pull did and did not establish,
// using release browse's inspectionDetails.checks type so the two cannot drift.
type PullInspectionDetails struct {
	Checks InspectionChecks `json:"checks"`
}
