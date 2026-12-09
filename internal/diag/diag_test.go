package diag

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDiag(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Diag Suite")
}

var _ = Describe("activeSys and threshold", func() {
	const mib = 1024 * 1024

	It("stays below threshold when Sys is high but HeapReleased accounts for the excess", func() {
		mem := runtime.MemStats{
			Sys:          2000 * mib,
			HeapReleased: 1500 * mib,
		}

		Expect(activeSys(mem)).To(Equal(uint64(500 * mib)))
		Expect(shouldDump(mem)).To(BeFalse())
	})

	It("crosses threshold when active system memory reaches dumpThresholdBytes", func() {
		mem := runtime.MemStats{
			Sys:          1500 * mib,
			HeapReleased: 100 * mib,
		}

		Expect(activeSys(mem)).To(Equal(uint64(1400 * mib)))
		Expect(shouldDump(mem)).To(BeTrue())
	})

	It("does not underflow when HeapReleased exceeds Sys", func() {
		mem := runtime.MemStats{
			Sys:          200 * mib,
			HeapReleased: 500 * mib,
		}

		Expect(activeSys(mem)).To(Equal(uint64(0)))
		Expect(shouldDump(mem)).To(BeFalse())

		equalMem := runtime.MemStats{Sys: 200 * mib, HeapReleased: 200 * mib}
		Expect(activeSys(equalMem)).To(Equal(uint64(0)))
	})
})

var _ = Describe("writeProfiles", func() {
	It("creates private directories and files and prunes old profiles to the ring size", func() {
		dumpDir := filepath.Join(GinkgoT().TempDir(), "profiles")

		stamps := []string{
			"20261209-000001",
			"20261209-000002",
			"20261209-000003",
			"20261209-000004",
			"20261209-000005",
		}

		for _, stamp := range stamps {
			Expect(writeProfiles(dumpDir, stamp)).To(Succeed())
		}

		dirInfo, err := os.Stat(dumpDir)
		Expect(err).NotTo(HaveOccurred())
		Expect(dirInfo.Mode().Perm()).To(Equal(os.FileMode(0o700)))

		heaps, err := filepath.Glob(filepath.Join(dumpDir, "heap-*.pprof"))
		Expect(err).NotTo(HaveOccurred())
		Expect(heaps).To(HaveLen(dumpRingSize))

		stacks, err := filepath.Glob(filepath.Join(dumpDir, "goroutine-*.txt"))
		Expect(err).NotTo(HaveOccurred())
		Expect(stacks).To(HaveLen(dumpRingSize))

		for _, path := range append(heaps, stacks...) {
			info, err := os.Stat(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
			Expect(info.Size()).To(BeNumerically(">", 0))
		}

		Expect(filepath.Join(dumpDir, "heap-20261209-000001.pprof")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dumpDir, "heap-20261209-000002.pprof")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dumpDir, "heap-20261209-000005.pprof")).To(BeAnExistingFile())
		Expect(filepath.Join(dumpDir, "goroutine-20261209-000001.txt")).NotTo(BeAnExistingFile())
		Expect(filepath.Join(dumpDir, "goroutine-20261209-000005.txt")).To(BeAnExistingFile())
	})
})
