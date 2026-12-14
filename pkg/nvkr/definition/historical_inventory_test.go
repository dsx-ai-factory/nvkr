// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import "context"

// Reconstruct historical records without admitting the retired authored syntax.
func loadHistoricalComposite(ctx context.Context, root, path string) (Composition, error) {
	read := RootReader(root)
	raw, err := read(ctx, path)
	if err != nil {
		return Composition{}, err
	}
	return AdmitComposite(ctx, path, raw, read)
}
