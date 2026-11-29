package content

import "crypto/sha256"

// Candidate slots hold no pointers or interface values. Zero is a sentinel;
// the configured admission limit is at most 1024, so uint16 links are enough.
// Removed slots form a free list and are reused before the slice grows.
type publicSearchAdmissionSlot struct {
	digest       [sha256.Size]byte
	older, newer uint16
}

type publicSearchAdmissionQueue struct {
	slots                []publicSearchAdmissionSlot
	oldest, newest, free uint16
	size                 int
}

func (queue *publicSearchAdmissionQueue) Len() int { return queue.size }

func (queue *publicSearchAdmissionQueue) pushFront(digest [sha256.Size]byte, limit int) uint16 {
	if queue.slots == nil {
		queue.slots = make([]publicSearchAdmissionSlot, 1, limit+1)
	}
	index := queue.free
	if index != 0 {
		queue.free = queue.slots[index].newer
	} else {
		index = uint16(len(queue.slots))
		queue.slots = append(queue.slots, publicSearchAdmissionSlot{})
	}
	queue.slots[index] = publicSearchAdmissionSlot{digest: digest, older: queue.newest}
	if queue.newest != 0 {
		queue.slots[queue.newest].newer = index
	} else {
		queue.oldest = index
	}
	queue.newest = index
	queue.size++
	return index
}

func (queue *publicSearchAdmissionQueue) remove(index uint16) {
	slot := queue.slots[index]
	if slot.older != 0 {
		queue.slots[slot.older].newer = slot.newer
	} else {
		queue.oldest = slot.newer
	}
	if slot.newer != 0 {
		queue.slots[slot.newer].older = slot.older
	} else {
		queue.newest = slot.older
	}
	queue.slots[index] = publicSearchAdmissionSlot{newer: queue.free}
	queue.free = index
	queue.size--
}
