// SPDX-License-Identifier: MIT

// Package docs embeds the documents the steier binary prints.
package docs

import _ "embed"

// Reference is reference.md, which steier reference prints.
//
//go:embed reference.md
var Reference string
