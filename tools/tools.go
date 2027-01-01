// Copyright IBM Corp. 2021, 2026
// SPDX-License-Identifier: MPL-2.0

// Package tools generates the documentation. The tools it needs are pinned by
// the tool directive in go.mod, except for tofu and jq.
package tools

//go:generate tofu fmt -recursive ../examples/
//go:generate ./generate-docs.sh
