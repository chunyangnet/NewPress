package virtualcurrency

type operationLookupKey struct {
	actor   int64
	request string
}

// The index is derived from the immutable operation prefix. Build it only
// after file validation, then extend it only after a successful commit, under
// the same lock that publishes data. It is never part of the persisted format.
func (s *FileStore) indexOperations(start int) {
	if s.operationPositions == nil {
		s.operationPositions = make(map[operationLookupKey]int, len(s.data.Operations))
		start = 0
	}
	for position := start; position < len(s.data.Operations); position++ {
		op := s.data.Operations[position]
		s.operationPositions[operationLookupKey{op.ActorID, op.RequestID}] = position
	}
}

// Callers already hold the ledger's read or write lock.
func (s *FileStore) findOperation(actor int64, request string) (Operation, bool) {
	position, ok := s.operationPositions[operationLookupKey{actor, request}]
	if !ok {
		return Operation{}, false
	}
	return s.data.Operations[position], true
}
