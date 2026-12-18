package page

// ResourceNames holds the resource names that content selects with an
// operator: fonts with Tf and XObjects with Do.
type ResourceNames struct {
	Fonts    map[string]struct{}
	XObjects map[string]struct{}
}

// inlineImageRescanFactor bounds the bytes read while rescanning after inline
// images, as a multiple of the content length.
const inlineImageRescanFactor = 8

// ScanResourceNames returns the font and XObject names that content selects.
// The result can include names the content does not select, but when ok is
// true it omits none.
//
// The scan does not decode inline images, so it cannot tell where the data of
// one ends. After the first inline image it therefore rescans from every
// position that could end one and keeps the names of every scan. ok is false
// when the scan cannot vouch for the result: a name is longer than the
// tokenizer keeps, or rescanning exceeds its bound.
func ScanResourceNames(content []byte) (names ResourceNames, ok bool) {
	scanner := resourceNameScanner{
		content: content,
		names: ResourceNames{
			Fonts:    map[string]struct{}{},
			XObjects: map[string]struct{}{},
		},
	}

	dataStart, found := scanner.scan(0)
	if found {
		scanner.rescanInlineImages(dataStart)
	}

	return scanner.names, !scanner.failed
}

type resourceNameScanner struct {
	content []byte
	names   ResourceNames
	// visited marks the positions a rescan has started a token at. It is nil
	// until the first inline image.
	visited []uint64
	budget  int
	failed  bool
}

// scan reads tokens from start. It stops at the end of the content, at a
// position an earlier scan continued from, or at inline image data, whose
// start it returns.
func (s *resourceNameScanner) scan(start uint32) (inlineData uint32, found bool) {
	tokens := newStreamParser(s.content)
	tokens.SetPos(start)

	// pending is the last name operand since the previous operator.
	pending := ""
	for !s.failed {
		pos := tokens.GetPos()
		if s.reached(pos, pending == "") {
			return 0, false
		}

		element := tokens.ParseNextElement()
		s.spend(int(tokens.GetPos() - pos))
		switch element {
		case ElemEndOfData:
			return 0, false
		case ElemName:
			pending = s.name(tokens.GetWord())
		case ElemKeyword:
			if string(tokens.GetWord()) == "ID" {
				return tokens.GetPos(), true
			}
			s.selectResource(string(tokens.GetWord()), pending)
			pending = ""
		}
	}

	return 0, false
}

func (s *resourceNameScanner) name(word []byte) string {
	if len(word) >= kMaxWordLength {
		// The tokenizer truncated the name, so it cannot be matched against a
		// resource dictionary.
		s.failed = true
	}

	return nameDecode(word[1:])
}

func (s *resourceNameScanner) selectResource(operator, name string) {
	if name == "" {
		return
	}
	switch operator {
	case "Tf":
		s.names.Fonts[name] = struct{}{}
	case "Do":
		s.names.XObjects[name] = struct{}{}
	}
}

// rescanInlineImages scans from every position after dataStart that could
// follow the end of inline image data: the bytes "EI" followed by whitespace,
// a delimiter, or the end of the content.
func (s *resourceNameScanner) rescanInlineImages(dataStart uint32) {
	s.visited = make([]uint64, len(s.content)/64+1)
	s.budget = inlineImageRescanFactor*len(s.content) + 1<<16

	for i := int(dataStart); i+1 < len(s.content) && !s.failed; i++ {
		if s.content[i] != 'E' || s.content[i+1] != 'I' {
			continue
		}
		if end := i + 2; end < len(s.content) && !charIsWhitespace(s.content[end]) && !charIsDelimiter(s.content[end]) {
			continue
		}
		// A scan that reaches further inline image data stops there. The
		// positions after it are already candidates of this loop.
		s.scan(uint32(i + 2))
	}
}

// reached records that a rescan is at a token boundary and reports whether
// the scan can stop there. Tokens from a boundary do not depend on how a scan
// arrived, so a scan with no pending name operand adds nothing to an earlier
// scan that continued from the same boundary.
func (s *resourceNameScanner) reached(pos uint32, noPendingName bool) bool {
	if s.visited == nil {
		return false
	}
	word, bit := pos/64, uint64(1)<<(pos%64)
	seen := s.visited[word]&bit != 0
	s.visited[word] |= bit

	return seen && noPendingName
}

func (s *resourceNameScanner) spend(n int) {
	if s.visited == nil {
		return
	}
	s.budget -= n
	if s.budget < 0 {
		s.failed = true
	}
}
