# PDF text extraction uses poppler's pdftotext

PDF text is extracted by shelling out to `pdftotext` (poppler-utils). The pure-Go PDF libraries scramble column order, tables and ligatures, and bad text produces bad Chunks and bad answers. The cost is a debian-slim runtime image instead of distroless (about 30 MB more) plus one external binary. DOCX, HTML and CSV are still extracted in pure Go.
