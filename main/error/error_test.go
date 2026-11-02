package error

import (
	"fmt"
	"testing"

	"github.com/pkg/errors"
)

var DuplicateError = fmt.Errorf("duplicate error")

func TestError(t *testing.T) {
	err := returnErrorFunc()
	t.Logf("is duplicate error: %v", errors.Is(err, DuplicateError))
}

func returnErrorFunc() error {
	return DuplicateError
}

// errors.Is 返回true的情况
// case 1 使用 fmt.Errorf 配合 %w 动词包装了目标错误：
func TestError2(t *testing.T) {
	var ErrNotFound = errors.New("not found")
	newErr := fmt.Errorf("database layer: %w", ErrNotFound)
	t.Logf("equal: %v", errors.Is(newErr, ErrNotFound))
}

// case 2 自定义错误类型实现了 Is 方法
type MyError struct{ Code int }

func (e *MyError) Error() string { return "my error" }
func (e *MyError) Is(target error) bool {
	t, ok := target.(*MyError)
	return ok && e.Code == t.Code
}

func TestError3(t *testing.T) {
	err := &MyError{Code: 404}
	t.Logf("is duplicate error: %v", errors.Is(err, &MyError{Code: 404}))
}

type MyError2 struct {
	Msg     string
	MyError error
}

func (e *MyError2) Error() string { return e.Msg }

func (e *MyError2) Unwrap() error { return e.MyError }

func TestError4(t *testing.T) {
	e1 := &MyError{Code: 400}
	e2 := &MyError2{
		Msg:     "my error",
		MyError: e1,
	}
	t.Log(errors.Is(e2, e1))
}

func TestError5(t *testing.T) {
	err := &MyError3{Code: 404, Msg: "not found"}
	wrapped := fmt.Errorf("api call failed: %w", err)

	var target *MyError3
	if errors.As(wrapped, &target) {
		fmt.Println("got MyError:", target.Code, target.Msg) // got MyError: 404 not found
	}
}

type MyError3 struct {
	Code int
	Msg  string
}

func (e *MyError3) Error() string { return e.Msg }

func TestError6(t *testing.T) {
	wrapErr := fmt.Errorf("wrap error 6, err %s: %w", Error66.Error(), Error6)
	t.Log(errors.Is(wrapErr, Error6))
}

var Error6 = errors.New("error 6")
var Error66 = errors.New("error 66")
