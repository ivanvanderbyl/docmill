package document

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ivanvanderbyl/docmill/v2/pkg/parser/internal/objects"
)

// PageOrderedLayout locates the page sections of a file written by
// WritePageOrdered.
type PageOrderedLayout struct {
	// PageOffsets holds one byte offset per page plus a final entry that ends
	// the last page section. Page i occupies [PageOffsets[i], PageOffsets[i+1]).
	PageOffsets []int64
}

const (
	ownerDocument int32 = -1
	ownerShared   int32 = -2

	// pageOrderedFlushSize bounds the serialised bytes held before they reach
	// the destination, so a large document is not buffered twice.
	pageOrderedFlushSize = 1 << 20

	maxDirectObjectDepth = 512
)

// WritePageOrdered serialises the whole document with the objects that only
// one page uses stored contiguously, so a reader that fetches byte ranges gets
// them in one range per page. Object numbers and contents match WritePDF,
// except that a page whose resource dictionary lists fonts or XObjects it does
// not use is written with its own trimmed dictionary; see trimPageResources.
// The file is laid out as:
//
//	header
//	one section per page: objects that only this page uses
//	objects used by more than one page, such as fonts, grouped by the first
//	page that uses them
//	document objects: outlines, destinations, structure tree, forms
//	page dictionaries in page order
//	catalog and page tree
//	cross-reference stream
//
// Non-stream objects are packed into compressed object streams, and the
// cross-reference data is a compressed stream, so the output is PDF 1.5 or
// later. Page dictionaries sit with the page tree at the end of the file so
// that locating a page never requires another page's section.
//
// Output is streamed, so an error after validation can leave partial output.
func (d *Document) WritePageOrdered(ctx context.Context, w io.Writer) (PageOrderedLayout, error) {
	if err := ctx.Err(); err != nil {
		return PageOrderedLayout{}, err
	}
	if d == nil || d.prs == nil {
		return PageOrderedLayout{}, fmt.Errorf("write page-ordered PDF: nil document")
	}
	if w == nil {
		return PageOrderedLayout{}, fmt.Errorf("write page-ordered PDF: nil writer")
	}

	objs, lastObjNum := d.objectsForWrite()
	if err := d.prs.DecryptionError(); err != nil {
		return PageOrderedLayout{}, err
	}
	if lastObjNum == 0 {
		return PageOrderedLayout{}, fmt.Errorf("write page-ordered PDF: no indirect objects")
	}

	pages := make([]*objects.Dictionary, d.GetPageCount())
	for i := range pages {
		pages[i] = d.GetPageDict(i)
	}
	pages, lastObjNum, err := trimPageResources(ctx, objs, lastObjNum, pages)
	if err != nil {
		return PageOrderedLayout{}, err
	}

	sections, err := sectionsForPages(ctx, objs, lastObjNum, pages)
	if err != nil {
		return PageOrderedLayout{}, err
	}

	file := newPackedFileWriter(w, lastObjNum, pageOrderedFlushSize)
	file.writeHeader(d.prs.FileVersion())

	layout := PageOrderedLayout{
		PageOffsets: make([]int64, 0, len(sections.pages)+1),
	}
	for _, section := range sections.pages {
		if err := ctx.Err(); err != nil {
			return PageOrderedLayout{}, err
		}
		layout.PageOffsets = append(layout.PageOffsets, file.offset())
		file.writeSection(objs, section)
	}
	layout.PageOffsets = append(layout.PageOffsets, file.offset())

	for _, group := range sections.shared {
		file.writeSection(objs, group)
	}
	file.writeSection(objs, sections.document)
	file.writeSection(objs, sections.pageDicts)
	file.writeSection(objs, sections.structure)
	if err := file.finish(d.trailerForWrite(lastObjNum)); err != nil {
		return PageOrderedLayout{}, err
	}

	return layout, nil
}

// pageSections groups object numbers by the part of the file they belong to.
type pageSections struct {
	// pages holds, per page, the objects only that page uses, excluding the
	// page dictionary itself.
	pages [][]uint32
	// shared groups objects by the first page that uses them, in page order,
	// so objects used together, such as one chapter's fonts and their font
	// programs, sit together.
	shared [][]uint32
	// document holds objects no page reaches, other than the page tree.
	document []uint32
	// pageDicts lists page dictionaries in page order.
	pageDicts []uint32
	// structure holds the catalog and the page tree nodes.
	structure []uint32
}

// sectionsForPages groups the objects in objs by the pages that use them.
// pages holds the page dictionaries as they are stored in objs.
func sectionsForPages(
	ctx context.Context,
	objs map[uint32]objects.Object,
	lastObjNum uint32,
	pages []*objects.Dictionary,
) (pageSections, error) {
	owners := newPageOwners(objs, lastObjNum, pages)
	for i, page := range pages {
		if err := ctx.Err(); err != nil {
			return pageSections{}, err
		}
		owners.claimPage(page, int32(i))
	}

	sections := pageSections{
		pages:     make([][]uint32, len(pages)),
		pageDicts: owners.pageDictNumbers(pages),
	}
	var shared []uint32
	for objNum := uint32(1); objNum <= lastObjNum; objNum++ {
		obj := objs[objNum]
		if obj == nil || owners.isPage[objNum] {
			continue
		}
		switch owner := owners.owner[objNum]; {
		case owner == ownerShared:
			shared = append(shared, objNum)
		case owner != ownerDocument:
			sections.pages[owner] = append(sections.pages[owner], objNum)
		case isPageTreeNodeOrCatalog(obj):
			sections.structure = append(sections.structure, objNum)
		default:
			sections.document = append(sections.document, objNum)
		}
	}

	sections.shared = owners.groupByFirstPage(shared)

	return sections, nil
}

// pageOwners assigns every indirect object to the single page that reaches it,
// to ownerShared when several pages reach it, or to ownerDocument when no page
// does. Reachability follows references from a page dictionary and from the
// attributes the page inherits from its nearest ancestor that declares them.
// It stops at the page tree and catalog, as page copying does. The result
// depends only on reachability, not on traversal order.
type pageOwners struct {
	objs  map[uint32]objects.Object
	owner []int32
	// firstPage is the lowest page index that reaches each claimed object.
	// Pages are claimed in ascending order, so the first claim sets it.
	firstPage []int32
	// isPage marks page dictionaries by object number so that references between
	// pages, such as link destinations, do not pull one page into another.
	isPage []bool
	// claiming is the index of the page whose references are being followed.
	claiming int32
	stack    []ownerClaim
}

type ownerClaim struct {
	objNum uint32
	owner  int32
}

func newPageOwners(objs map[uint32]objects.Object, lastObjNum uint32, pages []*objects.Dictionary) *pageOwners {
	owners := &pageOwners{
		objs:      objs,
		owner:     make([]int32, int(lastObjNum)+1),
		firstPage: make([]int32, int(lastObjNum)+1),
		isPage:    make([]bool, int(lastObjNum)+1),
	}
	for i := range owners.owner {
		owners.owner[i] = ownerDocument
	}
	for _, page := range pages {
		if page != nil && int(page.GetObjNum()) < len(owners.isPage) {
			owners.isPage[page.GetObjNum()] = true
		}
	}

	return owners
}

// groupByFirstPage splits objNums into runs that share a first page, ordered
// by that page. Object-number order is kept inside each run.
func (o *pageOwners) groupByFirstPage(objNums []uint32) [][]uint32 {
	slices.SortStableFunc(objNums, func(a, b uint32) int {
		return cmp.Compare(o.firstPage[a], o.firstPage[b])
	})

	var groups [][]uint32
	start := 0
	for i := 1; i <= len(objNums); i++ {
		if i < len(objNums) && o.firstPage[objNums[i]] == o.firstPage[objNums[start]] {
			continue
		}
		groups = append(groups, objNums[start:i])
		start = i
	}

	return groups
}

// pageDictNumbers lists each page dictionary once, in page order.
func (o *pageOwners) pageDictNumbers(pages []*objects.Dictionary) []uint32 {
	listed := make([]bool, len(o.isPage))
	objNums := make([]uint32, 0, len(pages))
	for _, page := range pages {
		if page == nil {
			continue
		}
		objNum := page.GetObjNum()
		if objNum == 0 || int(objNum) >= len(listed) || listed[objNum] {
			continue
		}
		listed[objNum] = true
		objNums = append(objNums, objNum)
	}

	return objNums
}

// claimPage assigns everything the page uses to the page: what its dictionary
// references, and what the attributes it inherits from the page tree
// reference. The dictionary itself stays with the page tree.
func (o *pageOwners) claimPage(page *objects.Dictionary, index int32) {
	if page == nil {
		return
	}
	o.claiming = index
	for _, key := range page.GetKeys() {
		if key == "Parent" {
			continue
		}
		o.pushReferences(page.GetObjectFor(key), index, 1)
	}
	for _, key := range inheritablePageKeys {
		if page.KeyExist(key) {
			continue
		}
		o.pushReferences(inheritedPageValue(page, key), index, 1)
	}
	o.drain()
}

func (o *pageOwners) drain() {
	for len(o.stack) > 0 {
		claim := o.stack[len(o.stack)-1]
		o.stack = o.stack[:len(o.stack)-1]

		current := o.owner[claim.objNum]
		if current == claim.owner || current == ownerShared {
			continue
		}
		obj := o.objs[claim.objNum]
		if obj == nil || o.isPage[claim.objNum] || pageStructureType(obj) != "" {
			continue
		}

		owner := claim.owner
		if current == ownerDocument {
			o.firstPage[claim.objNum] = o.claiming
		} else {
			// A second page reached this object, so it and everything it
			// references can no longer live in one page's section.
			owner = ownerShared
		}
		o.owner[claim.objNum] = owner
		o.pushReferences(obj, owner, 0)
	}
}

// pushReferences queues the indirect objects that value references directly.
// Nested direct containers are searched to a fixed depth, which also bounds
// direct cycles introduced by in-memory edits.
func (o *pageOwners) pushReferences(value objects.Object, owner int32, depth int) {
	if value == nil || depth > maxDirectObjectDepth {
		return
	}
	if ref := objects.ToReference(value); ref != nil {
		o.push(ref.GetRefObjNum(), owner)
		return
	}
	if depth > 0 && !value.IsInline() {
		o.push(value.GetObjNum(), owner)
		return
	}

	switch v := value.(type) {
	case *objects.Array:
		for i := range v.Len() {
			o.pushReferences(v.GetObjectAt(i), owner, depth+1)
		}
	case *objects.Dictionary:
		o.pushDictionaryReferences(v, owner, depth)
	case *objects.Stream:
		o.pushDictionaryReferences(v.Dict(), owner, depth)
	}
}

func (o *pageOwners) pushDictionaryReferences(dict *objects.Dictionary, owner int32, depth int) {
	if dict == nil {
		return
	}
	for _, key := range dict.GetKeys() {
		o.pushReferences(dict.GetObjectFor(key), owner, depth+1)
	}
}

func (o *pageOwners) push(objNum uint32, owner int32) {
	if objNum == 0 || int64(objNum) >= int64(len(o.owner)) {
		return
	}
	o.stack = append(o.stack, ownerClaim{
		objNum: objNum,
		owner:  owner,
	})
}

// pageStructureType returns "page", "pages", or "catalog" for a page tree
// object or the catalog, and "" for anything else.
func pageStructureType(obj objects.Object) string {
	dict := objects.ToDictionary(obj)
	if dict == nil {
		return ""
	}
	switch kind := strings.ToLower(dict.GetNameFor("Type")); kind {
	case "page", "pages", "catalog":
		return kind
	default:
		return ""
	}
}

func isPageTreeNodeOrCatalog(obj objects.Object) bool {
	kind := pageStructureType(obj)

	return kind == "pages" || kind == "catalog"
}
