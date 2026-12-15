package network

import "math/bits"

// Bitset is a set of facility indices. A production network has tens of
// thousands of facilities and well over a hundred thousand connections, and the
// resolver intersects a target set with a context's set for every connection and
// every order profile; a map per set would not fit, and would not be fast.
//
// A nil Bitset is the empty set for every read.
type Bitset []uint64

// NewBitset is an empty set able to hold the indices 0..n-1.
func NewBitset(size int) Bitset { return make(Bitset, (size+63)/64) }

// Set adds i.
func (b Bitset) Set(i int) { b[i/64] |= 1 << (uint(i) % 64) }

// Has reports whether i is in the set.
func (b Bitset) Has(i int) bool {
	wordIndex := i / 64
	return i >= 0 && wordIndex < len(b) && b[wordIndex]&(1<<(uint(i)%64)) != 0
}

// Clone is a copy that shares nothing with b.
func (b Bitset) Clone() Bitset { return append(Bitset(nil), b...) }

// And keeps only what other also holds.
func (b Bitset) And(other Bitset) {
	for i := range b {
		if i < len(other) {
			b[i] &= other[i]
		} else {
			b[i] = 0
		}
	}
}

// AndNot removes everything other holds.
func (b Bitset) AndNot(other Bitset) {
	for i := range min(len(b), len(other)) {
		b[i] &^= other[i]
	}
}

// Or adds everything other holds. b must be at least as long as other, which every set
// built for one [Network] is.
func (b Bitset) Or(other Bitset) {
	for i := range min(len(b), len(other)) {
		b[i] |= other[i]
	}
}

// Count is the number of members.
func (b Bitset) Count() int {
	count := 0
	for _, word := range b {
		count += bits.OnesCount64(word)
	}
	return count
}

// Empty reports whether the set has no members.
func (b Bitset) Empty() bool {
	for _, word := range b {
		if word != 0 {
			return false
		}
	}
	return true
}

// Each calls visit with every member, in ascending order.
func (b Bitset) Each(visit func(i int)) {
	for wordIndex, word := range b {
		for word != 0 {
			t := bits.TrailingZeros64(word)
			visit(wordIndex*64 + t)
			word &= word - 1
		}
	}
}

// First is up to limit members, in ascending order, without visiting the rest.
func (b Bitset) First(limit int) []int {
	out := make([]int, 0, limit)
	for wordIndex, word := range b {
		for word != 0 && len(out) < limit {
			out = append(out, wordIndex*64+bits.TrailingZeros64(word))
			word &= word - 1
		}
		if len(out) == limit {
			return out
		}
	}
	return out
}
