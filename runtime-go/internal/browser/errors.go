package browser

import "fmt"

// errPageMissing reports an unknown browser id.
func errPageMissing(id string) error {
	return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
}