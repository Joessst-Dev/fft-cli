//go:build unix

package network_test

import (
	"os"
	"path/filepath"
	"syscall"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

var _ = Describe("a layered config whose base is a FIFO", func() {
	It("refuses a symlink to a FIFO named .yaml without waiting for a writer", func() {
		// given
		dir := layered(map[string]string{"tenant.yaml": "version: 1\nextends: base.yaml\n"})
		Expect(syscall.Mkfifo(filepath.Join(dir, "pipe.yaml"), 0o600)).To(Succeed())
		Expect(os.Symlink(filepath.Join(dir, "pipe.yaml"), filepath.Join(dir, "base.yaml"))).To(Succeed())

		// when
		_, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))

		// then
		Expect(problems(err)).To(ConsistOf(HaveField("Message", ContainSubstring("is not a regular file"))))
	})
})
