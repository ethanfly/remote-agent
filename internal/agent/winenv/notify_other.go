//go:build !windows

package winenv

import "fmt"

func NotifyPopup(title, body string, isErr bool) {
	fmt.Printf("[%s] %s\n", title, body)
}
