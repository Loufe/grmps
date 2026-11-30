// The Jaro-Winkler comparison is adapted from github.com/hbollon/go-edlib v1.7.0,
// distributed under this license:
//
// The MIT License (MIT)
//
// Copyright (c) 2020 Hugo Bollon
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package importplan

import "slices"

// jaroWinklerSimilarity compares Unicode code points with float32 arithmetic.
// It retains the historical prefix boost even for Jaro scores below 0.7.
func jaroWinklerSimilarity(a, b string) float32 {
	left, right := []rune(a), []rune(b)
	score := jaroSimilarity(left, right)
	if score == 0 || score == 1 {
		return score
	}
	prefix := 0
	for prefix < min(4, len(left), len(right)) && left[prefix] == right[prefix] {
		prefix++
	}
	// The conversion rounds the product before the sum, as the historical
	// scores did; without it arm64 fuses the two into one multiply-add.
	return score + float32(0.1*float32(prefix)*(1-score))
}

func jaroSimilarity(left, right []rune) float32 {
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	if slices.Equal(left, right) {
		return 1
	}
	window := max(len(left), len(right))/2 - 1
	leftMatched, rightMatched := make([]bool, len(left)), make([]bool, len(right))
	matches := 0
	for i, r := range left {
		for j := max(0, i-window); j < min(len(right), i+window+1); j++ {
			if r == right[j] && !rightMatched[j] {
				leftMatched[i], rightMatched[j] = true, true
				matches++
				break
			}
		}
	}
	if matches == 0 {
		return 0
	}
	var transpositions float32
	next := 0
	for i, matched := range leftMatched {
		if !matched {
			continue
		}
		for !rightMatched[next] {
			next++
		}
		if left[i] != right[next] {
			transpositions++
		}
		next++
	}
	transpositions /= 2
	return (float32(matches)/float32(len(left)) + float32(matches)/float32(len(right)) + (float32(matches)-transpositions)/float32(matches)) / 3
}
