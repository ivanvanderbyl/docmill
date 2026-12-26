package document

import (
	"bytes"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/objects"
)

// trimmedPageOpenBytes approximates what each page with its own resource
// dictionary adds to the page dictionaries and the cross-reference stream,
// which a reader fetches before it shows any page.
const trimmedPageOpenBytes = 8

// trimmingOpenCost returns the bytes that pages with their own resource
// dictionaries add to what a reader fetches to open the file, if every one of
// pageCount pages gets a dictionary.
func trimmingOpenCost(pageCount int) int64 {
	return int64(pageCount) * trimmedPageOpenBytes
}

// serialisedSize returns the bytes that value takes, before compression, in
// the object that holds it. An indirect object takes the size of a reference.
func serialisedSize(value objects.Object) int64 {
	var buf bytes.Buffer
	writePDFObject(&buf, value, map[objects.Object]bool{})

	return int64(buf.Len())
}

// listedStreams records the streams that the fonts and XObjects of one
// resource dictionary reach, such as font programs and image data. Streams
// that the dictionary's other entries also reach are left out, because a page
// reaches them whatever fonts and XObjects it lists.
//
// Only streams are recorded. The writer packs other objects into object
// streams, which a reader fetches whole, so listing fewer of them spares the
// reader nothing.
type listedStreams struct {
	entries []listedEntry
	// total is the size of the recorded streams, each counted once.
	total int64
	// otherBytes is the serialised size of the dictionary's entries other
	// than its fonts and XObjects, which every trimmed copy repeats.
	otherBytes int64
}

// trimmedSize returns the bytes that trimmed, a copy of the dictionary with
// fewer fonts or XObjects, takes before compression. That bounds what the
// copy adds to the section of the page that gets it.
func (s *listedStreams) trimmedSize(trimmed *objects.Dictionary) int64 {
	size := s.otherBytes
	for _, category := range trimmedCategories {
		if entries := trimmed.GetObjectFor(category); entries != nil {
			size += entrySize(category, entries)
		}
	}

	return size
}

// entrySize returns the serialised size of a dictionary entry.
func entrySize(key string, value objects.Object) int64 {
	return int64(len(" /")+len(key)+len(" ")) + serialisedSize(value)
}

type listedEntry struct {
	category string
	name     string
	streams  []listedStream
}

type listedStream struct {
	objNum uint32
	size   int64
}

// spared returns the size of the streams that only unused entries reach. used
// holds the names a page selects, by category. Streams that the page reaches
// from outside its resource dictionary, such as from an annotation, are
// counted too.
func (s *listedStreams) spared(used map[string]map[string]struct{}, reach *streamReach) int64 {
	stamp := reach.nextStamp()
	for _, entry := range s.entries {
		if _, ok := used[entry.category][entry.name]; !ok {
			continue
		}
		for _, stream := range entry.streams {
			reach.visited[stream.objNum] = stamp
		}
	}

	var spared int64
	for _, entry := range s.entries {
		if _, ok := used[entry.category][entry.name]; ok {
			continue
		}
		for _, stream := range entry.streams {
			if reach.visited[stream.objNum] == stamp {
				continue
			}
			reach.visited[stream.objNum] = stamp
			spared += stream.size
		}
	}

	return spared
}

// streamReach finds the streams reachable from an object. Like pageOwners, it
// follows references and stops at the page tree and the catalog.
type streamReach struct {
	objs map[uint32]objects.Object
	// visited holds, per object number, the stamp of the last walk that
	// visited the object.
	visited []uint32
	stamp   uint32
	stack   []uint32
}

func newStreamReach(objs map[uint32]objects.Object, lastObjNum uint32) *streamReach {
	return &streamReach{
		objs:    objs,
		visited: make([]uint32, int(lastObjNum)+1),
	}
}

func (r *streamReach) nextStamp() uint32 {
	r.stamp++

	return r.stamp
}

// listed records the streams that the fonts and XObjects of resources reach.
func (r *streamReach) listed(resources *objects.Dictionary) *listedStreams {
	// Objects that the other entries reach keep this stamp while the fonts
	// and XObjects are walked, so those walks skip them.
	others := r.nextStamp()
	out := &listedStreams{}
	for _, key := range resources.GetKeys() {
		if key == fontCategory || key == xobjectCategory {
			continue
		}
		value := resources.GetObjectFor(key)
		r.appendStreams(nil, value, others, others)
		out.otherBytes += entrySize(key, value)
	}

	for _, category := range trimmedCategories {
		entries := resources.GetDictFor(category)
		if entries == nil {
			continue
		}
		for _, name := range entries.GetKeys() {
			streams := r.appendStreams(nil, entries.GetObjectFor(name), r.nextStamp(), others)
			if len(streams) == 0 {
				continue
			}
			out.entries = append(out.entries, listedEntry{
				category: category,
				name:     name,
				streams:  streams,
			})
		}
	}
	out.total = out.spared(nil, r)

	return out
}

// appendStreams appends the streams reachable from value, which is held in a
// container. It marks each object it visits with stamp, and passes over the
// objects that already carry stamp or skip.
func (r *streamReach) appendStreams(dst []listedStream, value objects.Object, stamp, skip uint32) []listedStream {
	r.stack = appendReferences(r.stack[:0], value, 1)
	for len(r.stack) > 0 {
		objNum := r.stack[len(r.stack)-1]
		r.stack = r.stack[:len(r.stack)-1]

		if int64(objNum) >= int64(len(r.visited)) {
			continue
		}
		if last := r.visited[objNum]; last == stamp || last == skip {
			continue
		}
		r.visited[objNum] = stamp

		obj := r.objs[objNum]
		if obj == nil || pageStructureType(obj) != "" {
			continue
		}
		if stream := objects.ToStream(obj); stream != nil {
			dst = append(dst, listedStream{
				objNum: objNum,
				size:   int64(stream.GetRawSize()),
			})
		}
		r.stack = appendReferences(r.stack, obj, 0)
	}

	return dst
}

// appendReferences appends the numbers of the indirect objects that value
// references directly. depth is 0 when value is the object being read, and
// greater for a value held in a container. Nested direct containers are
// searched to a fixed depth, which also bounds direct cycles introduced by
// in-memory edits.
func appendReferences(dst []uint32, value objects.Object, depth int) []uint32 {
	if value == nil || depth > maxDirectObjectDepth {
		return dst
	}
	if ref := objects.ToReference(value); ref != nil {
		return append(dst, ref.GetRefObjNum())
	}
	if depth > 0 && !value.IsInline() {
		return append(dst, value.GetObjNum())
	}

	switch v := value.(type) {
	case *objects.Array:
		for i := range v.Len() {
			dst = appendReferences(dst, v.GetObjectAt(i), depth+1)
		}
	case *objects.Dictionary:
		dst = appendDictionaryReferences(dst, v, depth)
	case *objects.Stream:
		dst = appendDictionaryReferences(dst, v.Dict(), depth)
	}

	return dst
}

func appendDictionaryReferences(dst []uint32, dict *objects.Dictionary, depth int) []uint32 {
	if dict == nil {
		return dst
	}
	for _, key := range dict.GetKeys() {
		dst = appendReferences(dst, dict.GetObjectFor(key), depth+1)
	}

	return dst
}
