# Page-ordered output validation

This report covers `(*parser.Document).WritePageOrdered`, the `pdfhttp` handler,
and two parser changes made with them: page lookup and cross-reference loading
no longer take quadratic time on large documents. The comparison baseline is
`d7d26a6`. All runs used one 8-vCPU Intel Xeon 2.60 GHz Linux sandbox. Each
figure is one measurement, not a statistical claim.

The APIs are documented in
[Serve page ranges over HTTP](../pdf-operations.md#serve-page-ranges-over-http).

## Extraction is unchanged

Both runs used the 200-PDF DPBench corpus, the native-only tool configuration,
and separate output directories. The Markdown outputs of the two runs are
byte-identical.

Corpus manifest SHA-256: `3871a39de784975ca22500be7cf02e3ac28e47ce760a972282372ea83147e5d3`.

| Metric | Baseline | Current | Delta |
| --- | ---: | ---: | ---: |
| milliseconds_per_page | 27.588979570000003 | 27.24074706 | -0.34823251000000255 |
| cases | 200 | 200 | 0 |
| errors | 0 | 0 | 0 |
| extraction_accuracy | 0.9209395511341057 | 0.9209395511341057 | 0.0 |
| reading_order_nid | 0.8933053681369454 | 0.8933053681369454 | 0.0 |
| table_structure_teds | 0.7631260499558336 | 0.7631260499558336 | 0.0 |
| heading_level_mhs | 0.7681181181181179 | 0.7681181181181179 | 0.0 |

## Test documents

| Name | Source | Pages | Size in bytes |
| --- | --- | ---: | ---: |
| arXiv paper | <https://arxiv.org/pdf/1706.03762> | 15 | 2,215,244 |
| IRS Publication 17 | <https://www.irs.gov/pub/irs-pdf/p17.pdf> | 142 | 3,088,632 |
| NIST SP 800-53 Rev. 5 | <https://nvlpubs.nist.gov/nistpubs/SpecialPublications/NIST.SP.800-53r5.pdf> | 492 | 6,073,678 |
| Intel SDM, combined volumes | <https://cdrdv2.intel.com/v1/dl/getContent/671200> | 5,364 | 26,664,929 |
| Synthetic, flat page tree | Generated | 5,000 | 81,952,675 |
| Synthetic, nested page tree | Generated | 5,000 | 81,992,675 |

The public files were downloaded on 2026-12-17 and can change. Each synthetic
page has its own content stream and its own 64 by 64 pixel image, and all pages
share one 200 KB stream. The synthetic files store all content streams first,
then all images, then all resource dictionaries, then all page dictionaries.

## Opening large documents

Time to open the document, before any page-ordered output is written:

| Document | Baseline | Current |
| --- | ---: | ---: |
| NIST SP 800-53 Rev. 5 | 20.1 s | 0.4 s |
| Intel SDM, combined volumes | Not finished after 127 s | 2.7 s |

Both files use cross-reference streams with compressed entries. The baseline
recomputed the highest object number once per compressed entry.

Writing the page-ordered file after opening took 1.3 s for the Intel SDM and
0.3 s for each synthetic file. Before the page lookup change, the same write of
the flat synthetic file took 3.0 s, and a CPU profile attributed 2.4 s of it to
page lookup.

## Output conformance

- `qpdf --check` (QPDF 12.2.0) reports no syntax or stream encoding errors for
  the page-ordered output of all six documents.
- `pdftotext -layout` (Poppler 25.03.0) produces byte-identical text for the
  source and the page-ordered output of the four public documents. The largest
  comparison is 17.8 MB of text for the Intel SDM.
- PDF.js 6.5.438 in Chromium rendered page 2,682 of the Intel SDM and page
  2,500 of the flat synthetic file from the source and from the page-ordered
  output. The renderings were compared by inspection, not by pixel difference.
- `task check` equivalents (`gofmt -l`, `go vet ./...`, `go test ./...`) and
  `go test -race ./...` pass.

Page-ordered output size in bytes:

| Document | Source | Page-ordered |
| --- | ---: | ---: |
| arXiv paper | 2,215,244 | 1,811,102 |
| IRS Publication 17 | 3,088,632 | 3,093,983 |
| NIST SP 800-53 Rev. 5 | 6,073,678 | 5,904,496 |
| Intel SDM, combined volumes | 26,664,929 | 26,033,741 |
| Synthetic, flat page tree | 81,952,675 | 81,736,888 |
| Synthetic, nested page tree | 81,992,675 | 81,737,746 |

## Bytes a viewer downloads to show one page

PDF.js 6.5.438 ran in Node.js with `disableAutoFetch`, `disableStream`, and its
default 65,536-byte range size. Each run opened the document, loaded the middle
page, built its operator list, and read its text and annotations. The figures
count bytes read from response bodies, including the first request that PDF.js
cancels after the first chunk. The source file was served with plain range
support. The page-ordered file was served by `pdfhttp.Handler`.

| Document | Page | Source: requests | Source: bytes | Page-ordered: requests | Page-ordered: bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| arXiv paper | 7 | 11 | 838,988 | 5 | 369,310 |
| IRS Publication 17 | 71 | 8 | 467,192 | 7 | 407,007 |
| NIST SP 800-53 Rev. 5 | 246 | 11 | 634,190 | 11 | 596,080 |
| Intel SDM, combined volumes | 2,682 | 8 | 450,529 | 11 | 605,773 |
| Synthetic, flat page tree | 2,500 | 20 | 1,212,323 | 7 | 341,176 |
| Synthetic, nested page tree | 2,500 | 16 | 924,643 | 7 | 342,034 |

The page-ordered output reduces transfer when the source stores a page's
objects far apart, which the synthetic files do by construction. The arXiv
paper also needs less than half the bytes. For the IRS and NIST files, the
difference is at most one range request.

The Intel SDM result is worse than its source by 155,244 bytes. Both files need
seven requests to open. After that, the source needs one more request to show
this page. The page-ordered output needs four: one for the page dictionary, one
for the page section, and two for objects shared with other pages. Page
dictionaries are stored together near the end of the file because PDF.js reads
every earlier sibling in a page tree node to locate a page. In a flat page
tree, storing each page dictionary with its page would make PDF.js read every
earlier page section.

## Limits

- The transfer figures cover six documents, one page each, and one viewer.
  They do not predict the result for other documents or viewers.
- The page-interval form of the handler was checked for the bytes it returns
  and their reported position. No viewer integration that supplies those bytes
  to PDF.js was built or measured.
- Network latency was not measured. All requests were local.
