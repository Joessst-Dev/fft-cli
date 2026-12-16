package emulator

import (
	"fmt"
	"io"

	"github.com/gofiber/fiber/v2"
)

// requestLogger writes one line per request — method, URL, status, request-body size
// — to out. It is the emulator's answer to the test harness's request recorder: with
// --verbose you see exactly what fft put on the wire.
func requestLogger(out io.Writer) fiber.Handler {
	if out == nil {
		out = io.Discard
	}
	return func(request *fiber.Ctx) error {
		size := len(request.Body())
		err := request.Next()
		fmt.Fprintf(out, "%s %s -> %d (%d bytes in)\n",
			request.Method(), request.OriginalURL(), request.Response().StatusCode(), size)
		return err
	}
}
