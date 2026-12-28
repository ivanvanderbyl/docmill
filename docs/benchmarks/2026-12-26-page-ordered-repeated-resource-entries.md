# Page-ordered output: repeated resource entries

This report covers one change to `(*parser.Document).WritePageOrdered`. When
the writer gives pages their own resource dictionaries, each new dictionary
repeats the entries that the writer does not change, such as `Pattern`. The
writer now stores such an entry once, as a new object that the new
dictionaries refer to, when the entry is more than about 128 bytes larger than
a reference. The comparison baseline is `409fc8d`. All runs used one 8-vCPU
Intel Xeon 2.60 GHz Linux sandbox.

The behaviour is documented in
[Serve page ranges over HTTP](../pdf-operations.md#serve-page-ranges-over-http).

## Test documents

The documents are those of the
[resource dictionary cost validation](2026-12-19-page-ordered-resource-dictionary-cost.md):
six documents that their producers wrote with one resource dictionary for all
pages, and three documents that pikepdf rewrote so that pages share resource
dictionaries.

## Output size

The resource dictionary of the Hibernate 3.6 reference lists 136 patterns in a
`Pattern` dictionary of 2,008 bytes. The baseline writes that dictionary into
the new resource dictionary of each of the 406 pages. The current output stores
it once.

| Document | Baseline: bytes | Current: bytes |
| --- | ---: | ---: |
| Hibernate 3.6 reference | 2,138,814 | 1,896,578 |

The page sections of the Hibernate output hold 2,068,684 bytes in the baseline
and 1,825,806 bytes in the current output. The writer that gave no page its own
resource dictionary, `044a636`, wrote 1,775,415 bytes for this document.

The current output is byte-identical to the baseline output for the eight
other documents: the Apache Derby reference manual, the GnuCash guide, the
PostgreSQL 17 manual, the Spring Framework 3.2 reference, the Subversion book,
and the three rewritten documents. None of them repeats an entry that is large
enough. The largest repeated entries of the Hibernate document that stay in
each new resource dictionary are its `Shading` dictionary of 114 bytes and its
`ColorSpace` dictionary of 41 bytes.

The current output is also byte-identical to the baseline output for five
documents whose pages get no new resource dictionary: the arXiv paper, IRS
Publication 17, NIST SP 800-53 Rev. 5, the Intel SDM, and ISO 32000-1.

## Bytes a viewer downloads to show one page

The method is that of the
[page-ordered output validation](2026-12-17-page-ordered-output.md): PDF.js
6.5.438 in Node.js with `disableAutoFetch` and `disableStream`, served by
`pdfhttp.Handler`. Each run opened the Hibernate document, loaded one page,
built its operator list, and read its text and annotations. Each page was
measured once.

Mean bytes per page, with the total number of requests in parentheses:

| Range size in bytes | Pages measured | Baseline | Current |
| ---: | ---: | ---: | ---: |
| 256 | 5 | 32,906 (192) | 32,693 (190) |
| 1,024 | 5 | 35,108 (122) | 36,174 (122) |
| 4,096 | 9 | 49,398 (115) | 52,012 (99) |
| 65,536 | 9 | 245,551 (46) | 280,023 (48) |

The pages are at 10% to 90% of the page count, in steps of 10% for nine pages
and of 20% for five pages.

With 256-byte ranges, PDF.js downloads about the same number of bytes from
both outputs. The differences at larger range sizes come from where range
boundaries fall in each file. With 65,536-byte ranges, PDF.js downloaded
238,270 bytes from the baseline and 258,178 bytes from the current output at
most pages. The difference of 19,908 bytes equals the difference between the
final partial ranges of the two files, which are 41,662 and 61,570 bytes. The
size of that range follows from the size of each file modulo 65,536. PDF.js
also made a sixth request at three of the nine pages of the current output and
at one page of the baseline.

## Output conformance

- PDF.js produces the same sequence of drawing operators and the same text for
  every page of the Hibernate document and of its current output.
- MuPDF 1.25.1 rendered all 406 pages of the baseline output and of the current
  output at 40 dpi. All pages are pixel-identical.
- `pdftotext` (Poppler 25.03.0) produces byte-identical text for the Hibernate
  document and its current output.
- `qpdf --check` (QPDF 12.2.0) reports no errors and no warnings for the
  current output.

The time to write the Hibernate output was 245, 280, and 298 ms for the
baseline and 247, 223, and 232 ms for the current writer, in three alternating
runs.

Extraction was not measured. The change is limited to code that only
`WritePageOrdered` calls.

## Limits

- One document of the nine has an entry that the writer stores once. The
  report does not show the effect on a document with other repeated entries.
- For a viewer that requests 65,536-byte ranges, the smaller file cost more
  bytes per page in this measurement, because of where range boundaries fall.
  The writer does not model the ranges that a viewer requests.
- The transfer figures cover one viewer, and each page was measured once.
- The renderings were compared at 40 dpi with one renderer.
- Network latency was not measured. All requests were local.
