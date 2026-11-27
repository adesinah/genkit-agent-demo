// Package calc has a few small helpers, and a couple of bugs for the agent to find.
package calc

// Average returns the mean of nums.
func Average(nums []int) float64 {
	sum := 0
	for _, n := range nums {
		sum += n
	}
	return float64(sum / len(nums))
}

// Max returns the largest value in nums.
func Max(nums []int) int {
	max := 0
	for _, n := range nums {
		if n > max {
			max = n
		}
	}
	return max
}
