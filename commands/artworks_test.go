package commands

import (
	"github.com/VTGare/boe-tea-go/messages"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("parseSkipIndices", func() {
	DescribeTable("accepts numbers and ranges separated by spaces or commas",
		func(raw string, want []int) {
			got, err := parseSkipIndices(raw)
			Expect(err).NotTo(HaveOccurred())

			keys := make([]int, 0, len(got))
			for k := range got {
				keys = append(keys, k)
			}

			Expect(keys).To(ConsistOf(want))
		},
		Entry("spaces", "1 3-5", []int{1, 3, 4, 5}),
		Entry("commas with spaces", "1, 3-5", []int{1, 3, 4, 5}),
		Entry("commas only", "1,3-5", []int{1, 3, 4, 5}),
		Entry("empty", "", []int{}),
	)

	It("rejects anything else", func() {
		_, err := parseSkipIndices("1, x")
		Expect(err).To(HaveOccurred())
	})

	It("accepts a range up to the cap", func() {
		got, err := parseSkipIndices("1-1000")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1000))
	})

	DescribeTable("rejects ranges that exceed the total index cap",
		func(raw string) {
			_, err := parseSkipIndices(raw)
			Expect(err).To(HaveOccurred())

			var userErr *messages.UserErr
			Expect(err).To(BeAssignableToTypeOf(userErr))
		},
		Entry("single range over cap", "1-1001"),
		Entry("huge single range", "1-1000000000"),
		Entry("chained ranges over cap", "1-500 501-1000 1001-1500"),
		Entry("overlapping chained ranges over cap", "1-500 1-500 1-500"),
	)
})
