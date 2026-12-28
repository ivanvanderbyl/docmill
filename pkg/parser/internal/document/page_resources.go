package document

import (
	"bytes"
	"context"
	"strconv"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/objects"
	pdfpage "github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/page"
)

const (
	fontCategory    = "Font"
	xobjectCategory = "XObject"

	// maxNestedContentDepth bounds how deeply content may nest through form
	// XObjects, glyph procedures, patterns, and soft masks.
	maxNestedContentDepth = 64
)

// trimmedCategories lists the resource categories that page resource trimming
// reduces. Content selects their entries only by name, with the Tf and Do
// operators, so a content scan finds every use. Entries of the other
// categories can also be reached from inside other objects, and are kept.
var trimmedCategories = [...]string{fontCategory, xobjectCategory}

// trimPageResources gives a page its own resource dictionary when the one it
// uses lists fonts or XObjects that the page does not use. A dictionary shared
// by several pages lists what all of them use, which makes every listed
// object look shared and leaves nothing to store with one page.
//
// A page's own dictionary also costs a reader bytes: the dictionary itself,
// and a share of the page dictionaries and cross-reference data that grow with
// each new object; see trimmingOpenCost. A page gets a dictionary only when
// the entries it would stop listing reach more stream bytes than that, so a
// document whose unused entries are, for example, fonts without font programs
// is written with the dictionaries it has.
//
// The document's objects are not modified. In objs, a trimmed page is replaced
// by a copy of its dictionary whose Resources entry refers to a new object.
// An entry that several new dictionaries repeat is stored once, as another
// new object; see shareRepeatedEntries. The function returns the page
// dictionaries to write, in page order, and the highest object number in use.
//
// A page keeps its dictionary when a scan of its content cannot be relied on,
// for example when a content stream does not decode.
func trimPageResources(
	ctx context.Context,
	objs map[uint32]objects.Object,
	lastObjNum uint32,
	pages []*objects.Dictionary,
) ([]*objects.Dictionary, uint32, error) {
	trimmer := pageResourceTrimmer{
		objs:       objs,
		lastObjNum: lastObjNum,
		scans:      map[*objects.Stream]contentScan{},
		written:    map[uint32]*objects.Dictionary{},
		openCost:   trimmingOpenCost(len(pages)),
		reach:      newStreamReach(objs, lastObjNum),
		listed:     map[*objects.Dictionary]*listedStreams{},
		copies:     map[*objects.Dictionary][]*objects.Dictionary{},
	}

	out := make([]*objects.Dictionary, len(pages))
	for i, page := range pages {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		out[i] = trimmer.pageToWrite(page)
	}
	trimmer.shareRepeatedEntries()

	return out, trimmer.lastObjNum, nil
}

type pageResourceTrimmer struct {
	objs       map[uint32]objects.Object
	lastObjNum uint32
	// scans caches the names selected by content other than page content,
	// such as a form XObject, which many pages can use.
	scans map[*objects.Stream]contentScan
	// written maps a page's object number to the dictionary to write for it,
	// so a page listed twice in the page tree is trimmed once.
	written map[uint32]*objects.Dictionary
	// openCost is what a page's own dictionary adds to the bytes a reader
	// fetches to open the file.
	openCost int64
	reach    *streamReach
	// listed caches the streams that each resource dictionary's fonts and
	// XObjects reach, because many pages can use one dictionary.
	listed map[*objects.Dictionary]*listedStreams
	// copies holds the trimmed copies made of each resource dictionary, and
	// trimmedSources lists those dictionaries in the order they were first
	// trimmed, which keeps the numbering of new objects repeatable.
	copies         map[*objects.Dictionary][]*objects.Dictionary
	trimmedSources []*objects.Dictionary
}

type contentScan struct {
	names pdfpage.ResourceNames
	ok    bool
}

func (t *pageResourceTrimmer) pageToWrite(page *objects.Dictionary) *objects.Dictionary {
	if page == nil || page.GetObjNum() == 0 {
		return page
	}
	if written, ok := t.written[page.GetObjNum()]; ok {
		return written
	}

	written := page
	if resources := t.trimmedResources(page); resources != nil {
		t.lastObjNum++
		resources.SetObjNum(t.lastObjNum)
		t.objs[t.lastObjNum] = resources

		written = shallowCopy(page)
		written.SetObjNum(page.GetObjNum())
		written.SetFor("Resources", resources)
		t.objs[page.GetObjNum()] = written
	}
	t.written[page.GetObjNum()] = written

	return written
}

// trimmedResources returns a copy of the page's resource dictionary without
// the fonts and XObjects the page does not use. It returns nil when there is
// nothing to remove, when removing it spares too little, or when the page's
// use cannot be established.
func (t *pageResourceTrimmer) trimmedResources(page *objects.Dictionary) *objects.Dictionary {
	resources := objects.ToDictionary(objects.Direct(inheritedPageValue(page, "Resources")))
	if resources == nil {
		return nil
	}
	if resources.GetDictFor(fontCategory) == nil && resources.GetDictFor(xobjectCategory) == nil {
		return nil
	}

	// No page can be spared more than everything the entries reach, so this
	// also saves reading the content of a document that has little to spare.
	streams := t.listedStreams(resources)
	if streams.total <= t.openCost {
		return nil
	}

	content, ok := pageContent(page)
	if !ok || everyEntryOccurs(resources, content) {
		return nil
	}
	names, ok := pdfpage.ScanResourceNames(content)
	if !ok {
		return nil
	}

	use := resourceUse{
		trimmer:   t,
		resources: resources,
		used: map[string]map[string]struct{}{
			fontCategory:    {},
			xobjectCategory: {},
		},
		seen: map[contentVisit]struct{}{},
	}
	use.visitNames(names, resourceScope{}, 0)
	use.visitUnnamed(resources, nil, 0)
	use.visitAnnotations(page)
	if use.failed {
		return nil
	}
	trimmed := use.trimmed()
	if trimmed == nil {
		return nil
	}
	if streams.spared(use.used, t.reach) <= streams.trimmedSize(trimmed)+t.openCost {
		return nil
	}
	t.recordCopy(resources, trimmed)

	return trimmed
}

func (t *pageResourceTrimmer) recordCopy(source, trimmed *objects.Dictionary) {
	if _, seen := t.copies[source]; !seen {
		t.trimmedSources = append(t.trimmedSources, source)
	}
	t.copies[source] = append(t.copies[source], trimmed)
}

// sharedObjectBytes bounds what a new object adds to the output besides its
// content. The object can need an object stream of its own, which takes about
// this much for its dictionary, its stream keywords, its compression framing,
// and two entries in the cross-reference stream.
const sharedObjectBytes = 128

// shareRepeatedEntries stores once each large entry that several trimmed
// copies of one resource dictionary repeat unchanged, such as a dictionary of
// patterns. The value becomes a new object that those copies refer to.
// Otherwise the section of every trimmed page would hold the value again, and
// the output would grow with the number of pages.
//
// The pages that share the object reach it as they reached the resource
// dictionary they were trimmed from, so it is stored with the objects that
// several pages use.
func (t *pageResourceTrimmer) shareRepeatedEntries() {
	for _, source := range t.trimmedSources {
		copies := t.copies[source]
		if len(copies) < 2 {
			continue
		}
		for _, key := range source.GetKeys() {
			t.shareEntry(key, source.GetObjectFor(key), copies)
		}
	}
}

// shareEntry replaces value, which copies hold under key, with one new object
// when a reference to that object is smaller than the value by more than the
// object can add; see sharedObjectBytes. A smaller value stays in each copy.
// Sharing it would save little, and a reader of one page would have to fetch
// the object from outside the page's section.
func (t *pageResourceTrimmer) shareEntry(key string, value objects.Object, copies []*objects.Dictionary) {
	shared := directContainerCopy(value)
	if shared == nil {
		return
	}

	repeats := 0
	for _, trimmed := range copies {
		if trimmed.GetObjectFor(key) == value {
			repeats++
		}
	}
	if repeats < 2 || serialisedSize(value)-referenceSize(t.lastObjNum+1) <= sharedObjectBytes {
		return
	}

	t.lastObjNum++
	shared.SetObjNum(t.lastObjNum)
	t.objs[t.lastObjNum] = shared
	for _, trimmed := range copies {
		if trimmed.GetObjectFor(key) == value {
			trimmed.SetFor(key, shared)
		}
	}
}

// directContainerCopy returns a new direct array or dictionary with the
// elements of value, which are shared and not cloned. It returns nil when
// value is not a direct array or dictionary.
func directContainerCopy(value objects.Object) objects.Object {
	if value == nil || !value.IsInline() {
		return nil
	}

	switch v := value.(type) {
	case *objects.Dictionary:
		return shallowCopy(v)
	case *objects.Array:
		out := objects.NewArray()
		for i := range v.Len() {
			out.Append(v.GetObjectAt(i))
		}

		return out
	default:
		return nil
	}
}

// referenceSize returns the bytes that a reference to object objNum takes.
func referenceSize(objNum uint32) int64 {
	return int64(len(strconv.FormatUint(uint64(objNum), 10)) + len(" 0 R"))
}

func (t *pageResourceTrimmer) listedStreams(resources *objects.Dictionary) *listedStreams {
	if cached, ok := t.listed[resources]; ok {
		return cached
	}

	streams := t.reach.listed(resources)
	t.listed[resources] = streams

	return streams
}

func (t *pageResourceTrimmer) scan(stream *objects.Stream) contentScan {
	if cached, ok := t.scans[stream]; ok {
		return cached
	}

	var result contentScan
	if content, ok := decodedContent(stream); ok {
		result.names, result.ok = pdfpage.ScanResourceNames(content)
	}
	t.scans[stream] = result

	return result
}

// resourceUse collects the fonts and XObjects of one page's resource
// dictionary that the page uses. Content nested in the page can also resolve
// a name in the page's dictionary: a form XObject, a Type 3 glyph procedure,
// a tiling pattern, a soft-mask group, or an annotation appearance that has
// no resource dictionary of its own, or whose dictionary lacks the name.
type resourceUse struct {
	trimmer   *pageResourceTrimmer
	resources *objects.Dictionary
	// used holds the selected names by category.
	used map[string]map[string]struct{}
	seen map[contentVisit]struct{}
	// failed is set when some content could not be scanned reliably.
	failed bool
}

// resourceScope is where content looks up a resource name before the page's
// resource dictionary.
type resourceScope struct {
	// own is the content's resource dictionary, or nil when it has none.
	own *objects.Dictionary
	// enclosing is the nearest resource dictionary of the content that
	// contains this content, or nil when that is the page.
	enclosing *objects.Dictionary
}

// contentVisit identifies nested content together with the dictionary that
// encloses it, because the names it leaves unresolved depend on both.
type contentVisit struct {
	object    objects.Object
	enclosing *objects.Dictionary
}

func (u *resourceUse) firstVisit(object objects.Object, enclosing *objects.Dictionary) bool {
	visit := contentVisit{
		object:    object,
		enclosing: enclosing,
	}
	if _, seen := u.seen[visit]; seen {
		return false
	}
	u.seen[visit] = struct{}{}

	return true
}

func (u *resourceUse) visitNames(names pdfpage.ResourceNames, scope resourceScope, depth int) {
	for name := range names.Fonts {
		u.resolve(fontCategory, name, scope, depth)
	}
	for name := range names.XObjects {
		u.resolve(xobjectCategory, name, scope, depth)
	}
}

func (u *resourceUse) resolve(category, name string, scope resourceScope, depth int) {
	if entry := categoryEntry(scope.own, category, name); entry != nil {
		u.visit(category, entry, scope.own, depth)
		return
	}

	// Viewers differ on where a name resolves when the content's own
	// dictionary lacks it: the enclosing content's dictionary or the page's.
	// Count both.
	if entry := categoryEntry(scope.enclosing, category, name); entry != nil {
		u.visit(category, entry, scope.enclosing, depth)
	}
	if _, used := u.used[category][name]; used {
		return
	}
	u.used[category][name] = struct{}{}
	if entry := categoryEntry(u.resources, category, name); entry != nil {
		u.visit(category, entry, nil, depth)
	}
}

func (u *resourceUse) visit(category string, entry objects.Object, enclosing *objects.Dictionary, depth int) {
	if category == fontCategory {
		u.visitFont(objects.ToDictionary(entry), enclosing, depth)
		return
	}
	u.visitForm(objects.ToStream(entry), enclosing, depth)
}

// visitFont scans the glyph procedures of a Type 3 font. Other fonts hold no
// content.
func (u *resourceUse) visitFont(font, enclosing *objects.Dictionary, depth int) {
	if font == nil || font.GetNameFor("Subtype") != "Type3" || !u.firstVisit(font, enclosing) {
		return
	}
	glyphs := font.GetDictFor("CharProcs")
	if glyphs == nil {
		return
	}

	own := font.GetDictFor("Resources")
	for _, glyph := range glyphs.GetKeys() {
		u.visitContent(glyphs.GetStreamFor(glyph), own, enclosing, depth)
	}
}

// visitForm scans a stream that holds content: a form XObject, a tiling
// pattern, a soft-mask group, or an appearance stream.
func (u *resourceUse) visitForm(stream *objects.Stream, enclosing *objects.Dictionary, depth int) {
	if stream == nil {
		return
	}
	switch stream.Dict().GetNameFor("Subtype") {
	case "Image", "PS":
		return
	}
	u.visitContent(stream, stream.Dict().GetDictFor("Resources"), enclosing, depth)
}

func (u *resourceUse) visitContent(stream *objects.Stream, own, enclosing *objects.Dictionary, depth int) {
	if stream == nil || u.failed || !u.firstVisit(stream, enclosing) {
		return
	}
	scan := u.trimmer.scan(stream)
	if !scan.ok || depth >= maxNestedContentDepth {
		u.failed = true
		return
	}

	scope := resourceScope{
		own:       own,
		enclosing: enclosing,
	}
	u.visitNames(scan.names, scope, depth+1)
	u.visitUnnamed(own, own, depth+1)
}

// visitUnnamed scans the content that a resource dictionary makes reachable
// through categories that are not trimmed: tiling patterns, and the soft-mask
// groups and fonts of graphics state dictionaries. Content nested in them has
// enclosing as its enclosing dictionary.
func (u *resourceUse) visitUnnamed(resources, enclosing *objects.Dictionary, depth int) {
	if resources == nil || !u.firstVisit(resources, enclosing) {
		return
	}

	if patterns := resources.GetDictFor("Pattern"); patterns != nil {
		for _, name := range patterns.GetKeys() {
			// Only a tiling pattern is a stream.
			u.visitForm(patterns.GetStreamFor(name), enclosing, depth)
		}
	}

	states := resources.GetDictFor("ExtGState")
	if states == nil {
		return
	}
	for _, name := range states.GetKeys() {
		state := states.GetDictFor(name)
		if state == nil {
			continue
		}
		if mask := state.GetDictFor("SMask"); mask != nil {
			u.visitForm(mask.GetStreamFor("G"), enclosing, depth)
		}
		if font := state.GetArrayFor(fontCategory); font != nil {
			u.visitFont(font.GetDictAt(0), enclosing, depth)
		}
	}
}

// visitAnnotations scans the appearance streams of the page's annotations.
// An appearance entry is a stream, or a dictionary of streams by state.
func (u *resourceUse) visitAnnotations(page *objects.Dictionary) {
	annotations := page.GetArrayFor("Annots")
	if annotations == nil {
		return
	}
	for i := range annotations.Len() {
		annotation := annotations.GetDictAt(i)
		if annotation == nil {
			continue
		}
		appearances := annotation.GetDictFor("AP")
		if appearances == nil {
			continue
		}
		for _, kind := range appearances.GetKeys() {
			u.visitAppearance(appearances.GetDirectObjectFor(kind))
		}
	}
}

func (u *resourceUse) visitAppearance(appearance objects.Object) {
	if stream := objects.ToStream(appearance); stream != nil {
		u.visitForm(stream, nil, 0)
		return
	}
	states := objects.ToDictionary(appearance)
	if states == nil {
		return
	}
	for _, state := range states.GetKeys() {
		u.visitForm(states.GetStreamFor(state), nil, 0)
	}
}

// trimmed returns a copy of the page's resource dictionary that lists only
// the used entries of each trimmed category, or nil when every entry is used.
// The copy shares the values of the source dictionary.
func (u *resourceUse) trimmed() *objects.Dictionary {
	var out *objects.Dictionary
	for _, category := range trimmedCategories {
		kept := u.usedEntries(category)
		if kept == nil {
			continue
		}
		if out == nil {
			out = shallowCopy(u.resources)
		}
		out.SetFor(category, kept)
	}

	return out
}

// usedEntries returns the used entries of a category, or nil when the
// category is absent or every entry is used.
func (u *resourceUse) usedEntries(category string) *objects.Dictionary {
	entries := u.resources.GetDictFor(category)
	if entries == nil {
		return nil
	}

	names := entries.GetKeys()
	kept := objects.NewDictionary()
	unused := false
	for _, name := range names {
		if _, used := u.used[category][name]; !used {
			unused = true
			continue
		}
		kept.SetFor(name, entries.GetObjectFor(name))
	}
	if !unused {
		return nil
	}

	return kept
}

// categoryEntry returns the object a resource dictionary lists under name in
// a category, or nil.
func categoryEntry(resources *objects.Dictionary, category, name string) objects.Object {
	if resources == nil {
		return nil
	}
	entries := resources.GetDictFor(category)
	if entries == nil {
		return nil
	}

	return entries.GetDirectObjectFor(name)
}

// everyEntryOccurs reports whether each font and XObject name that resources
// lists occurs in content as written. Such a page is treated as using every
// entry, which spares tokenizing the content of the common page whose
// dictionary lists only what it uses. A name can occur without being selected,
// for example inside a string, so the page can keep an entry it does not use.
// A name that does not occur as written can still be selected, through an
// escape or from nested content, so a false result decides nothing.
func everyEntryOccurs(resources *objects.Dictionary, content []byte) bool {
	for _, category := range trimmedCategories {
		entries := resources.GetDictFor(category)
		if entries == nil {
			continue
		}
		for _, name := range entries.GetKeys() {
			if !nameOccurs(content, name) {
				return false
			}
		}
	}

	return true
}

// nameOccurs reports whether content holds "/name" followed by the end of the
// content or by a byte that ends a name token.
func nameOccurs(content []byte, name string) bool {
	token := []byte("/" + name)
	for {
		at := bytes.Index(content, token)
		if at < 0 {
			return false
		}
		content = content[at+len(token):]
		if len(content) == 0 || endsNameToken(content[0]) {
			return true
		}
	}
}

// endsNameToken reports whether b is PDF whitespace or a delimiter.
func endsNameToken(b byte) bool {
	switch b {
	case 0, '\t', '\n', '\f', '\r', ' ', '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	default:
		return false
	}
}

// pageContent returns the page's decoded content. Content streams are joined
// with a space, as a viewer reads them, because an operator and its operands
// can lie in different streams. ok is false when a stream does not decode.
func pageContent(page *objects.Dictionary) (content []byte, ok bool) {
	switch contents := page.GetDirectObjectFor("Contents").(type) {
	case *objects.Stream:
		return decodedContent(contents)
	case *objects.Array:
		for i := range contents.Len() {
			stream := objects.ToStream(contents.GetDirectObjectAt(i))
			if stream == nil {
				continue
			}
			part, ok := decodedContent(stream)
			if !ok {
				return nil, false
			}
			content = append(content, part...)
			content = append(content, ' ')
		}
	}

	return content, true
}

func decodedContent(stream *objects.Stream) ([]byte, bool) {
	acc := objects.NewStreamAcc(stream)
	acc.LoadAllDataFiltered()
	if acc.Undecoded() {
		return nil, false
	}

	return acc.GetSpan(), true
}

// shallowCopy returns a new direct dictionary with the entries of dict. The
// values are shared, not cloned.
func shallowCopy(dict *objects.Dictionary) *objects.Dictionary {
	out := objects.NewDictionary()
	for _, key := range dict.GetKeys() {
		out.SetFor(key, dict.GetObjectFor(key))
	}

	return out
}
