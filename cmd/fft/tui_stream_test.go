package main

import (
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// streamedRun is what arrived on each stream of a run as chunks, and the run's
// result.
type streamedRun struct {
	stdout string
	stderr string
	result tui.Result
}

// awaitStreamed reads runner's events until run id is done, and returns what arrived
// on each stream as chunks, with the result.
func awaitStreamed(runner tui.Runner, id tui.RunID) streamedRun {
	GinkgoHelper()
	var out, errOut strings.Builder
	for {
		var event tui.RunEvent
		Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
		if event.ID != id {
			continue
		}
		if event.Chunk != nil {
			tuiStreamSpecCollectChunk(event, &out, &errOut)
			continue
		}
		if event.State == tui.RunDone {
			return streamedRun{stdout: out.String(), stderr: errOut.String(), result: event.Result}
		}
	}
}

// tuiStreamSpecCollectChunk appends a chunk event's bytes to the stream it came on.
func tuiStreamSpecCollectChunk(event tui.RunEvent, out, errOut *strings.Builder) {
	GinkgoHelper()
	Expect(event.State).To(Equal(tui.RunRunning), "output is not a change of state")
	Expect(event.Question).To(BeNil())
	if event.Chunk.Stderr {
		errOut.Write(event.Chunk.Bytes)
		return
	}
	out.Write(event.Chunk.Bytes)
}

var _ = Describe("a streaming run in the TUI", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
		harness.installFake(fakeManifest("weather"))
	})

	It("reports the output as it is produced, and the same bytes end up in the result", func() {
		// given
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{Args: []string{"weather"}, Stream: true})

		streamed := awaitStreamed(runner, id)

		// then
		Expect(streamed.result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", streamed.result.Stderr)

		Expect(streamed.stdout).NotTo(BeEmpty())
		Expect(streamed.stdout).To(Equal(string(streamed.result.Stdout)))
		Expect(streamed.stderr).To(Equal(string(streamed.result.Stderr)))
		Expect(streamed.stderr).To(ContainSubstring("fake component weather speaking"))
	})

	It("says nothing as it goes unless it was asked to", func() {
		// given
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{Args: []string{"version"}})

		streamed := awaitStreamed(runner, id)

		// then
		Expect(streamed.result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", streamed.result.Stderr)
		Expect(streamed.stdout).To(BeEmpty())
		Expect(streamed.stderr).To(BeEmpty())
		Expect(streamed.result.Stdout).NotTo(BeEmpty(), "the result still has all of it")
	})

	It("refuses a component it would not be showing", func() {
		// given
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{Args: []string{"weather"}})

		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.Usage))
		Expect(string(result.Stderr)).To(ContainSubstring("only shows for a run it is watching"))
	})
})

var _ = Describe("the streaming writer", func() {
	It("passes everything through to the run's own buffer", func() {
		// given
		buffer := &cappedBuffer{limit: 64}
		writer := &streamWriter{to: buffer, limit: 64}

		// when
		written, err := writer.Write([]byte("hello"))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(written).To(Equal(5))
		Expect(string(buffer.buf)).To(Equal("hello"))
	})

	It("hands over what was written, and starts again from empty", func() {
		// given
		writer := &streamWriter{to: &cappedBuffer{limit: 64}, limit: 64, stderr: true}
		_, _ = writer.Write([]byte("one"))
		_, _ = writer.Write([]byte("two"))

		// when
		chunk := writer.take()
		next := writer.take()

		// then
		Expect(chunk).NotTo(BeNil())
		Expect(chunk.Stderr).To(BeTrue())
		Expect(string(chunk.Bytes)).To(Equal("onetwo"))
		Expect(chunk.Dropped).To(BeFalse())

		Expect(next).To(BeNil(), "nothing has been written since")
	})

	It("keeps the newest bytes past its limit, and says it dropped the rest", func() {
		// given
		writer := &streamWriter{to: &cappedBuffer{limit: 1 << 20}, limit: 8}

		// when
		_, _ = writer.Write([]byte("0123456789abc"))
		chunk := writer.take()

		// then
		Expect(string(chunk.Bytes)).To(Equal("56789abc"), "the tail is what a live log shows")
		Expect(chunk.Dropped).To(BeTrue(), "a log tail that quietly loses lines is worse than one that says so")
	})

	It("remembers a chunk the UI never took", func() {
		// given
		writer := &streamWriter{to: &cappedBuffer{limit: 64}, limit: 64}
		writer.drop()
		_, _ = writer.Write([]byte("after"))

		// when
		chunk := writer.take()

		// then
		Expect(string(chunk.Bytes)).To(Equal("after"))
		Expect(chunk.Dropped).To(BeTrue())
	})
})

var _ = Describe("the component registry inside the TUI", func() {
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	// localComponent is a directory `component install --path` will accept.
	localComponent := func(name string) string {
		GinkgoHelper()
		sourceDir := GinkgoT().TempDir()
		manifest := fakeManifest(name)
		writeManifestFile(sourceDir, manifest)
		Expect(os.MkdirAll(filepath.Join(sourceDir, "bin"), 0o755)).To(Succeed())
		Expect(copyExecutable(fakeComponentBinary(), componentExecPath(sourceDir, manifest.Exec))).To(Succeed())
		harness.setenv(envFakeComponent, "1")
		return sourceDir
	}

	It("is read again after an install, so the new component is listed and can be run", func() {
		// given
		sourceDir := localComponent("weather")
		// The root has to exist before the runner takes its first scan, or the
		// registry it starts with is one of a directory that was never there.
		harness.componentRoot()
		runner := harness.newRunner()

		// when / then
		install := start(runner, tui.Invocation{Args: []string{"component", "install", "--path", sourceDir}})
		question := awaitQuestion(runner, install)
		Expect(question.Text).To(ContainSubstring("weather"))
		runner.Answer(install, question.ID, true)
		Expect(awaitDone(runner, install)[install].ExitCode).To(Equal(exitcode.OK))

		list := start(runner, tui.Invocation{Args: []string{"component", "list"}})
		result := awaitDone(runner, list)[list]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(string(result.Stdout)).To(ContainSubstring("weather"),
			"a component installed in the UI must not need a restart to be seen")

		// And its command is in the tree the next run builds.
		run := start(runner, tui.Invocation{Args: []string{"weather"}, Stream: true})
		Expect(awaitDone(runner, run)[run].ExitCode).To(Equal(exitcode.OK))
	})

	It("keeps the registry it has when the root cannot be read", func() {
		// given
		harness.installFake(fakeManifest("weather"))
		runner := harness.newRunner()

		before := runner.components.Load()
		Expect(before).NotTo(BeNil())
		_, found := before.Lookup("weather")
		Expect(found).To(BeTrue())

		// A missing root is not a read failure to component.Open — it is what a
		// machine with no components looks like, and produces no Problem — so it
		// would not be caught by rescanComponents' check and is not what this spec is
		// about. What must not replace a good scan with an empty one is a root that
		// exists but fails to list; breakComponentRoot forces exactly that, by
		// whatever means holds on the platform running this spec.
		root := before.Root()
		breakComponentRoot(root)

		// when
		runner.rescanComponents()
		after := runner.components.Load()
		_, stillFound := after.Lookup("weather")

		// then
		Expect(after).To(BeIdenticalTo(before), "a failed rescan must keep the last good registry")
		Expect(stillFound).To(BeTrue())
	})

	It("does nothing when components are disabled", func() {
		// given
		harness.setenv(component.EnvRoot, "")
		runner := harness.newRunner()

		was := runner.components.Load()

		// when
		runner.rescanComponents()

		// then
		Expect(runner.components.Load()).To(BeIdenticalTo(was), "there is no root to read")
	})
})
