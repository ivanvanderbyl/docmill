# Page-ordered output for shared resource dictionaries

This report covers one change to `(*parser.Document).WritePageOrdered`. When a
page's resource dictionary lists a font or an XObject that the page does not
use, the writer now gives the page its own resource dictionary without that
entry. The comparison baseline is `044a636`. All runs used one 8-vCPU Intel
Xeon 2.60 GHz Linux sandbox. Each figure is one measurement, not a statistical
claim.

The behaviour is documented in
[Serve page ranges over HTTP](../pdf-operations.md#serve-page-ranges-over-http).

## Test documents

The three public documents of the
[page-ordered output validation](2026-12-17-page-ordered-output.md) give each
page a resource dictionary that lists only what the page uses. To measure the
change, pikepdf rewrote each of them so that pages share resource dictionaries:

| Name | Derived from | Pages | Resource dictionaries after the rewrite | Size in bytes |
| --- | --- | ---: | --- | ---: |
| arXiv, inherited | arXiv paper | 15 | One, on the root of the page tree | 2,145,929 |
| IRS, shared | IRS Publication 17 | 142 | 49, each shared by consecutive pages | 3,159,251 |
| NIST, shared | NIST SP 800-53 Rev. 5 | 492 | 277, each shared by consecutive pages | 6,118,545 |

Each shared dictionary lists the union of the resources of its pages. In the
IRS and NIST files, a page starts a new dictionary when one of its resource
names refers to a different object than the same name in the current
dictionary.

## Bytes a viewer downloads to show one page

The method is that of the page-ordered output validation: PDF.js 6.5.438 in
Node.js with `disableAutoFetch`, `disableStream`, and a 65,536-byte range size,
served by `pdfhttp.Handler`. Each run opened the document, loaded one page,
built its operator list, and read its text and annotations.

| Document | Page | Baseline: bytes | Current: bytes |
| --- | ---: | ---: | ---: |
| arXiv, inherited | 7 | 1,793,151 | 355,255 |
| arXiv, inherited | 13 | 1,793,151 | 551,863 |
| IRS, shared | 71 | 420,889 | 363,830 |
| IRS, shared | 127 | 486,425 | 429,366 |
| NIST, shared | 246 | 592,555 | 541,307 |
| NIST, shared | 442 | 592,555 | 541,307 |

The baseline output of the arXiv file is 1,793,151 bytes, so PDF.js downloaded
all of it to show one page. The page sections of that output hold 49,798 bytes
in the baseline and 1,607,646 bytes in the current output.

## Output for documents without unused entries

The current output is byte-identical to the baseline output for seven
documents whose pages list only what they use: the arXiv paper, IRS Publication
17, NIST SP 800-53 Rev. 5, the Intel SDM, ISO 32000-1 (PDF 32000), and the two
synthetic 5,000-page files.

Time to write the page-ordered file after opening:

| Document | Baseline | Current |
| --- | ---: | ---: |
| NIST SP 800-53 Rev. 5 | 498 ms | 566 ms |
| Intel SDM, combined volumes | 2,679 ms | 2,938 ms |

The write time of the other five documents changed by less than the variation
between runs.

## Output conformance

- `qpdf --check` (QPDF 12.2.0) reports no syntax or stream encoding errors for
  the current output of the three rewritten documents.
- `pdftotext` (Poppler 25.03.0) produces byte-identical text for each rewritten
  document and its current output.
- MuPDF 1.25.1 rendered every page of each rewritten document and of its
  current output at 40 dpi. All 142 pages of the IRS file and all 492 pages of
  the NIST file are pixel-identical.
- For the arXiv file, 10 of 15 pages differ between the rewritten document and
  its current output, by at most 2 of 255 in a colour channel. On all 15 pages
  the current output is pixel-identical to the original arXiv paper. The
  rewritten document differs from the original paper on the same 10 pages, and
  the baseline output matches the rewritten document. The rewritten document
  was made from the original paper by changing only what each page's resource
  dictionary lists.

Page-ordered output size in bytes:

| Document | Baseline | Current |
| --- | ---: | ---: |
| arXiv, inherited | 1,793,151 | 1,797,047 |
| IRS, shared | 3,107,865 | 3,116,342 |
| NIST, shared | 5,966,507 | 5,980,795 |

## Limits

- The shared resource dictionaries were made by rewriting three documents. No
  document that a PDF producer wrote with shared dictionaries was measured. The
  [resource dictionary cost validation](2026-12-19-page-ordered-resource-dictionary-cost.md)
  measures six such documents.
- The transfer figures cover three documents, two pages each, and one viewer.
  They do not predict the result for other documents or viewers.
- The renderings were compared at 40 dpi with one renderer.
- Network latency was not measured. All requests were local.
