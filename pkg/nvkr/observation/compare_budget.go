// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

// privateBudget is a conservative allocation admission for the existing JSON
// encoder, not a wire codec or a validation of evidence. Fixed record allowances
// cover field names, scalar values and indentation; strings reserve JSON's worst
// case six-byte escaping. The rendered byte limit is checked independently.
type privateBudget int64

func (b *privateBudget) record(overhead int64, fields ...string) {
	*b -= privateBudget(overhead)
	for _, v := range fields {
		if *b < 0 {
			return
		}
		*b -= privateBudget(len(v)) * 6
	}
}
func (b *privateBudget) node(n Node) { b.record(256, n.Name, n.UID, n.OS, n.Architecture) }
func (b *privateBudget) gap(g Gap)   { b.record(128, g.Code, g.Detail) }
func (b *privateBudget) container(c ContainerImage) {
	b.record(512, c.Namespace, c.Pod, c.PodUID, string(c.ContainerType), c.Container, c.RequestedImage, c.RuntimeImageID, c.Digest, string(c.Status))
	b.node(c.Node)
}
func (b *privateBudget) instance(i ObservedInstanceComparison) {
	m := i.Measurement
	b.record(2048, i.Namespace, i.PodName, i.PodUID, i.NodeName, i.NodeUID, i.NodePlatform, i.ContainerName, string(i.ContainerType), i.RequestedImage, i.RawImageID, string(i.Outcome), i.Reason, string(m.IdentityLevel), m.ObservedDigest, string(m.ObservedDigestKind), m.LocalConfigID, m.ExpectedNativeDigest, m.ScopeNote)
}
func (b *privateBudget) capture(m *CaptureMetadata) {
	if m == nil {
		return
	}
	b.record(1024, m.ClusterUID, m.Scope.PodLabelSelector)
	for _, ns := range m.Scope.Namespaces {
		b.record(32, ns)
	}
	for _, l := range m.Lists {
		b.record(256, l.Resource, l.Namespace)
		for _, rv := range l.ResourceVersions {
			b.record(32, rv)
		}
	}
	for _, n := range m.Nodes {
		b.node(n)
	}
	for _, v := range m.SelectorMatches {
		b.record(256, v.Namespace, v.PodUID, v.Selector)
	}
}
func admitPrivateReport(r *ComparisonReport) bool {
	if len(r.Outputs) > MaxContainers || len(r.Unexpected) > MaxContainers || len(r.Ambiguous) > MaxContainers {
		return false
	}
	b := privateBudget(maxPrivateOutputBytes)
	b.record(2048, r.Assertion, r.Source.SHA256, string(r.CaptureCoverage), r.ReleaseID, string(r.OverallOutcome), r.TargetIdentity.ExpectedClusterUID, r.TargetIdentity.ObservedClusterUID, string(r.TargetIdentity.Status))
	for _, g := range r.Gaps {
		b.gap(g)
		if b < 0 {
			return false
		}
	}
	placements := 0
	for _, o := range r.Outputs {
		s := o.Selected
		b.record(2048, s.OutputName, string(s.Class), s.DigestDomain, s.SubjectDigest, s.Repository, o.Installation.Status, o.Installation.PlacementID, o.Installation.Detail, string(o.Outcome), o.Reason)
		for platform, digest := range s.ExpectedNativeManifests {
			b.record(128, platform, digest)
			if b < 0 {
				return false
			}
		}
		placements += len(o.Placements)
		if placements > maxPlacements {
			return false
		}
		for _, p := range o.Placements {
			b.record(2048, p.PlacementID, p.Selector.Namespace, p.Selector.PodNamePrefix, p.Selector.LabelSelector, p.Selector.ContainerName, string(p.Selector.ContainerType), p.ExpectedPlatform, string(p.RequiredIdentityLevel), string(p.Outcome), p.Reason, p.Coverage.Status)
			for _, g := range p.Coverage.Gaps {
				b.gap(g)
				if b < 0 {
					return false
				}
			}
			if len(p.Instances) > MaxContainers || len(p.AmbiguousInstances) > MaxContainers {
				return false
			}
			for _, i := range p.Instances {
				b.instance(i)
				if b < 0 {
					return false
				}
			}
			for _, i := range p.AmbiguousInstances {
				b.instance(i)
				if b < 0 {
					return false
				}
			}
		}
		if b < 0 {
			return false
		}
	}
	for _, c := range r.Unexpected {
		b.container(c)
		if b < 0 {
			return false
		}
	}
	for _, c := range r.Ambiguous {
		b.container(c)
		if b < 0 {
			return false
		}
	}
	return b >= 0
}
func admitPrivateSnapshot(s *Snapshot) bool {
	if len(s.Containers) > MaxContainers {
		return false
	}
	b := privateBudget(maxPrivateOutputBytes)
	b.record(2048, s.Assertion, s.Projection, s.Source.SHA256, s.APIVersion, s.Kind, string(s.Coverage))
	for _, c := range s.Containers {
		b.container(c)
		if b < 0 {
			return false
		}
	}
	for _, g := range s.Gaps {
		b.gap(g)
		if b < 0 {
			return false
		}
	}
	b.capture(s.Capture)
	if s.Live != nil {
		b.capture(captureMetadata(s))
		b.record(512, s.Live.Target)
		for _, o := range s.Live.Operations {
			b.record(256, o.Resource, o.Verb, o.Namespace)
			if b < 0 {
				return false
			}
		}
	}
	return b >= 0
}
