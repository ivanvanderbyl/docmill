# Page-ordered output: cost of per-page resource dictionaries

This report covers one change to `(*parser.Document).WritePageOrdered`. Since
`3e34e25`, the writer gives a page its own resource dictionary when the page's
dictionary lists a font or an XObject that the page does not use. The writer
now does so only when the removed entries reach more bytes of stream data than
the new dictionary adds to the output.

The report compares three versions of the writer:

- Untrimmed: `044a636`, which writes each page with the resource dictionary of
  the source.
- Always trimmed: `3e34e25`, which gives a page its own dictionary whenever the
  page's dictionary lists an unused font or XObject.
- Current: this change.

All runs used one 8-vCPU Intel Xeon 2.60 GHz Linux sandbox. The behaviour is
documented in
[Serve page ranges over HTTP](../pdf-operations.md#serve-page-ranges-over-http).

## Test documents

Each of these six public documents was written by its producer with one
resource dictionary that all pages share. None embeds a font program.

| Document | Producer in the document information | Pages | XObjects listed | Size in bytes |
| --- | --- | ---: | ---: | ---: |
| Apache Derby reference manual | Apache FOP Version 0.93 | 460 | 1 | 2,203,386 |
| GnuCash guide | Apache FOP Version 2.10 | 321 | 251 | 10,045,431 |
| Hibernate 3.6 reference | jDocBook Plugin for Maven | 406 | 377 | 2,204,403 |
| PostgreSQL 17 manual, A4 | Apache FOP Version 2.10 | 3,120 | 0 | 15,585,585 |
| Spring Framework 3.2 reference | Apache FOP Version 0.95 | 802 | 30 | 4,924,245 |
| Subversion book | Apache FOP Version 1.1 | 457 | 20 | 2,045,568 |

## Pages that get their own resource dictionary

| Document | Always trimmed | Current |
| --- | ---: | ---: |
| Apache Derby reference manual | 460 | 458 |
| GnuCash guide | 321 | 321 |
| Hibernate 3.6 reference | 406 | 406 |
| PostgreSQL 17 manual, A4 | 3,120 | 0 |
| Spring Framework 3.2 reference | 802 | 802 |
| Subversion book | 457 | 457 |

The current output of the PostgreSQL manual is byte-identical to its untrimmed
output. The manual lists 11 fonts and no XObjects, and its fonts reach 1,047
bytes of stream data in total.

The current outputs of the GnuCash, Hibernate, Spring, and Subversion documents
are byte-identical to their always-trimmed outputs.

The Derby manual lists one image of 5,393 bytes that more than one page draws.
The writer still gives a dictionary to the pages that do not draw it, because
the image is larger than the estimated cost of a dictionary for that document.

## Bytes a viewer downloads to show one page

The method is that of the
[page-ordered output validation](2026-12-17-page-ordered-output.md): PDF.js
6.5.438 in Node.js with `disableAutoFetch`, `disableStream`, and a 65,536-byte
range size, served by `pdfhttp.Handler`. Each run opened the document, loaded
one page, built its operator list, and read its text and annotations. Nine
pages of each document were measured, at 10% to 90% of the page count in steps
of 10%. Each page was measured once.

Mean bytes per page, with the total number of requests for the nine pages in
parentheses:

| Document | Untrimmed | Always trimmed | Current |
| --- | ---: | ---: | ---: |
| Apache Derby reference manual | 236,860 (46) | 248,245 (46) | 247,051 (46) |
| GnuCash guide | 8,766,553 (172) | 263,789 (47) | 263,789 (47) |
| Hibernate 3.6 reference | 464,695 (63) | 245,352 (46) | 245,352 (46) |
| PostgreSQL 17 manual, A4 | 403,483 (71) | 427,471 (74) | 403,483 (71) |
| Spring Framework 3.2 reference | 962,913 (85) | 260,882 (49) | 260,882 (49) |
| Subversion book | 409,638 (63) | 225,309 (45) | 225,309 (45) |

For the Derby manual, PDF.js downloaded 10,191 bytes more from the current
output than from the untrimmed output at seven of the nine pages, with the
same number of requests. At the two other pages, the difference also includes
one 65,536-byte range, once in each direction. PDF.js requests the range that
holds the end of the file when it opens a document. That range is 32,970 bytes
in the untrimmed output and 43,193 bytes in the current output, a difference
of 10,223 bytes. The size of that range follows from the size of each file
modulo 65,536, not from the content that a page needs.

## Documents rewritten to share resource dictionaries

The
[shared resource dictionary validation](2026-12-18-page-ordered-shared-resources.md)
measured three documents that pikepdf rewrote so that pages share resource
dictionaries.

| Document | Pages | Pages with their own dictionary: always trimmed | Pages with their own dictionary: current |
| --- | ---: | ---: | ---: |
| arXiv, inherited | 15 | 15 | 15 |
| IRS, shared | 142 | 136 | 121 |
| NIST, shared | 492 | 418 | 413 |

The current output of the arXiv file is byte-identical to its always-trimmed
output. PDF.js bytes for the two other files, by the method of the previous
section:

| Document | Page | Always trimmed | Current |
| --- | ---: | ---: | ---: |
| IRS, shared | 14 | 363,830 | 363,317 |
| IRS, shared | 42 | 363,830 | 363,317 |
| IRS, shared | 71 | 363,830 | 363,317 |
| IRS, shared | 99 | 363,830 | 363,317 |
| IRS, shared | 127 | 429,366 | 363,317 |
| NIST, shared | 49 | 672,379 | 671,827 |
| NIST, shared | 147 | 606,843 | 606,291 |
| NIST, shared | 246 | 541,307 | 606,291 |
| NIST, shared | 344 | 606,843 | 606,291 |
| NIST, shared | 442 | 541,307 | 540,755 |

The two rows that differ by more than 1,000 bytes differ by one 65,536-byte
range, once in each direction.

## Output size and write time

Page-ordered output size in bytes:

| Document | Untrimmed | Always trimmed | Current |
| --- | ---: | ---: | ---: |
| Apache Derby reference manual | 1,802,442 | 1,879,363 | 1,878,169 |
| GnuCash guide | 9,421,913 | 9,489,801 | 9,489,801 |
| Hibernate 3.6 reference | 1,775,415 | 2,138,614 | 2,138,614 |
| PostgreSQL 17 manual, A4 | 10,044,557 | 10,505,451 | 10,044,557 |
| Spring Framework 3.2 reference | 3,817,370 | 3,967,307 | 3,967,307 |
| Subversion book | 1,523,750 | 1,601,565 | 1,601,565 |

Time to write the page-ordered file after opening, as the median of three
alternating runs:

| Document | Always trimmed | Current |
| --- | ---: | ---: |
| PostgreSQL 17 manual, A4 | 1,259 ms | 481 ms |
| Hibernate 3.6 reference | 232 ms | 245 ms |
| Spring Framework 3.2 reference | 364 ms | 377 ms |
| NIST SP 800-53 Rev. 5 | 571 ms | 593 ms |
| ISO 32000-1 (PDF 32000) | 1,159 ms | 1,140 ms |
| Intel SDM, combined volumes | 2,856 ms | 2,913 ms |

The last three documents give each page a resource dictionary that lists only
what the page uses. Their current outputs are byte-identical to their
always-trimmed outputs.

## Output conformance

Only the Derby manual has a current output that neither earlier version wrote.

- PDF.js produces the same sequence of drawing operators and the same text
  for every page of the Derby manual and of its current output. The same holds
  for the PostgreSQL manual, the IRS file, and the NIST file.
- MuPDF 1.25.1 rendered all 460 pages of the Derby manual and of its current
  output at 40 dpi. All pages are pixel-identical.
- `pdftotext` (Poppler 25.03.0) produces byte-identical text for the Derby
  manual and its current output.
- `qpdf --check` (QPDF 12.2.0) reports no errors for the current outputs of the
  six documents. For five of them, all but the GnuCash guide, it reports the
  warning `input stream is complete but output may still be valid` for 1 to 12
  streams. It reports the same number of these warnings for the untrimmed
  output of each document, so this change does not cause them.

Extraction was not measured. The change is limited to code that only
`WritePageOrdered` calls.

## Limits

- The writer compares byte counts. It does not model the size of the ranges
  that a viewer requests. The Derby figures show that a range boundary can
  outweigh a saving of a few thousand bytes for one viewer and one range size.
- The transfer figures cover one viewer and one range size. Each page was
  measured once.
- The six documents come from one family of producers. Five declare Apache
  FOP, and none embeds a font program.
- The renderings were compared at 40 dpi with one renderer.
- Network latency was not measured. All requests were local.
