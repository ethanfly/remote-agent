// Package freehand embeds Microsoft's FreeHand agent runtime (MIT license) and
// the Remote Agent bridge scripts into the server binary.
package freehand

import "embed"

// Assets holds the upstream FreeHand runtime, prompt and our bridge scripts.
//
//go:embed runtime bridge prompt.md LICENSE
var Assets embed.FS
