package dgoutils_test

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"testing"

	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/disgoorg/disgo/rest"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestDgoUtils(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "DgoUtils Suite")
}

var _ = Describe("Range", func() {
	Describe("NewRange", func() {
		It("parses a normal range", func() {
			r, err := dgoutils.NewRange("2-5")

			Expect(err).NotTo(HaveOccurred())
			Expect(r.Low).To(Equal(2))
			Expect(r.High).To(Equal(5))
			Expect(r.Array()).To(Equal([]int{2, 3, 4, 5}))
		})

		It("parses a single-element range", func() {
			r, err := dgoutils.NewRange("7-7")

			Expect(err).NotTo(HaveOccurred())
			Expect(r.Array()).To(Equal([]int{7}))
		})

		It("allows a range at the MaxRangeSpan boundary", func() {
			r, err := dgoutils.NewRange(fmt.Sprintf("1-%d", dgoutils.MaxRangeSpan))

			Expect(err).NotTo(HaveOccurred())

			arr := r.Array()
			Expect(arr).To(HaveLen(dgoutils.MaxRangeSpan))
			Expect(arr[0]).To(Equal(1))
			Expect(arr[len(arr)-1]).To(Equal(dgoutils.MaxRangeSpan))
		})

		DescribeTable("rejects oversized ranges",
			func(input string) {
				_, err := dgoutils.NewRange(input)
				Expect(err).To(MatchError(dgoutils.ErrRangeTooLarge))
			},
			Entry("one past boundary", fmt.Sprintf("1-%d", dgoutils.MaxRangeSpan+1)),
			Entry("huge span", "1-1000000000"),
			Entry("up to math.MaxInt", fmt.Sprintf("1-%d", math.MaxInt)),
		)

		It("rejects low greater than high", func() {
			_, err := dgoutils.NewRange("10-5")
			Expect(err).To(MatchError(dgoutils.ErrRangeSyntax))
		})

		It("rejects strings without a dash", func() {
			_, err := dgoutils.NewRange("42")
			Expect(err).To(MatchError(dgoutils.ErrNotRange))
		})

		It("rejects non-numeric bounds", func() {
			_, err := dgoutils.NewRange("a-5")
			Expect(err).To(HaveOccurred())

			_, err = dgoutils.NewRange("1-b")
			Expect(err).To(HaveOccurred())
		})
	})

	Describe("Array hardening on direct Range values", func() {
		It("returns empty results when Low exceeds High", func() {
			r := &dgoutils.Range{Low: 5, High: 2}

			Expect(r.Array()).To(BeEmpty())
		})

		It("returns empty results for a nil receiver", func() {
			var r *dgoutils.Range

			Expect(r.Array()).To(BeEmpty())
		})

		It("terminates cleanly when High equals math.MaxInt", func() {
			r := &dgoutils.Range{Low: math.MaxInt - 2, High: math.MaxInt}

			Expect(r.Array()).To(Equal([]int{math.MaxInt - 2, math.MaxInt - 1, math.MaxInt}))
		})

		It("caps expansion from math.MinInt to math.MaxInt at MaxRangeSpan", func() {
			r := &dgoutils.Range{Low: math.MinInt, High: math.MaxInt}

			arr := r.Array()
			Expect(arr).To(HaveLen(dgoutils.MaxRangeSpan))
			Expect(arr[0]).To(Equal(math.MinInt))
			Expect(arr[len(arr)-1]).To(Equal(math.MinInt + dgoutils.MaxRangeSpan - 1))
		})
	})
})

var _ = Describe("IsNotFound", func() {
	It("returns true for 404 rest errors, including wrapped ones", func() {
		notFound := &rest.Error{Response: &http.Response{StatusCode: http.StatusNotFound}}

		Expect(dgoutils.IsNotFound(notFound)).To(BeTrue())
		Expect(dgoutils.IsNotFound(fmt.Errorf("delete failed: %w", notFound))).To(BeTrue())
	})

	It("returns false for other statuses, nil responses, non-rest errors, and typed-nil rest errors", func() {
		var typedNil *rest.Error

		Expect(dgoutils.IsNotFound(&rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}})).To(BeFalse())
		Expect(dgoutils.IsNotFound(&rest.Error{})).To(BeFalse())
		Expect(dgoutils.IsNotFound(errors.New("boom"))).To(BeFalse())
		Expect(dgoutils.IsNotFound(nil)).To(BeFalse())
		Expect(dgoutils.IsNotFound(typedNil)).To(BeFalse())
		Expect(dgoutils.IsNotFound(fmt.Errorf("wrapped: %w", typedNil))).To(BeFalse())
	})
})

var _ = Describe("IsForbidden", func() {
	It("returns true for 403 rest errors, including wrapped ones", func() {
		forbidden := &rest.Error{Response: &http.Response{StatusCode: http.StatusForbidden}}

		Expect(dgoutils.IsForbidden(forbidden)).To(BeTrue())
		Expect(dgoutils.IsForbidden(fmt.Errorf("send failed: %w", forbidden))).To(BeTrue())
	})

	It("returns false for other statuses, nil responses, non-rest errors, and typed-nil rest errors", func() {
		var typedNil *rest.Error

		Expect(dgoutils.IsForbidden(&rest.Error{Response: &http.Response{StatusCode: http.StatusNotFound}})).To(BeFalse())
		Expect(dgoutils.IsForbidden(&rest.Error{})).To(BeFalse())
		Expect(dgoutils.IsForbidden(errors.New("boom"))).To(BeFalse())
		Expect(dgoutils.IsForbidden(nil)).To(BeFalse())
		Expect(dgoutils.IsForbidden(typedNil)).To(BeFalse())
		Expect(dgoutils.IsForbidden(fmt.Errorf("wrapped: %w", typedNil))).To(BeFalse())
	})
})

var _ = Describe("IsReactionBlocked", func() {
	It("returns true for code 90001 rest errors, including wrapped ones", func() {
		blocked := &rest.Error{Code: rest.JSONErrorCodeReactionBlocked}

		Expect(dgoutils.IsReactionBlocked(blocked)).To(BeTrue())
		Expect(dgoutils.IsReactionBlocked(fmt.Errorf("react failed: %w", blocked))).To(BeTrue())
	})

	It("returns false for other codes, non-rest errors, and typed-nil rest errors", func() {
		var typedNil *rest.Error

		Expect(dgoutils.IsReactionBlocked(&rest.Error{Code: rest.JSONErrorCode(50013)})).To(BeFalse())
		Expect(dgoutils.IsReactionBlocked(&rest.Error{})).To(BeFalse())
		Expect(dgoutils.IsReactionBlocked(errors.New("boom"))).To(BeFalse())
		Expect(dgoutils.IsReactionBlocked(nil)).To(BeFalse())
		Expect(dgoutils.IsReactionBlocked(typedNil)).To(BeFalse())
		Expect(dgoutils.IsReactionBlocked(fmt.Errorf("wrapped: %w", typedNil))).To(BeFalse())
	})
})
