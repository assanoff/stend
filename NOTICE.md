# Third-party notices

stend is under the [MIT license](LICENSE). Its UI embeds files of others, which are in
`internal/ui/assets` and in the binary; [the README there](internal/ui/assets/README.md) has their
versions and sources. This file keeps their copyright notices and licenses.

| What | License | Copyright |
|---|---|---|
| mermaid 10.9.3 | [MIT](#mit) | Copyright (c) 2014 - 2022 Knut Sveidqvist |
| Sortable 1.15.2 | [MIT](#mit) | Copyright (c) 2019 All contributors to Sortable |
| Lucide icons 1.69.0 | [ISC](#isc) | Copyright (c) 2026 Lucide Icons and Contributors |
| the Lucide icons that come from Feather | [MIT](#mit) | Copyright (c) 2013-present Cole Bemis |
| htmx 4.0.2 and its extensions | 0BSD | asks for no notice |

`mermaid.min.js` is the file mermaid publishes, unchanged. The libraries mermaid 10.9.3 builds
into it:

| What | License | Copyright |
|---|---|---|
| elkjs 0.9 | [EPL-2.0](https://www.eclipse.org/legal/epl-2.0/) | Kiel University and others; the source is at <https://github.com/kieler/elkjs> |
| DOMPurify 3.1.6 | [Apache-2.0](https://www.apache.org/licenses/LICENSE-2.0) or [MPL-2.0](https://www.mozilla.org/MPL/2.0/) | Cure53 and other contributors; the source is at <https://github.com/cure53/DOMPurify> |
| web-worker | [Apache-2.0](https://www.apache.org/licenses/LICENSE-2.0) | the authors of <https://github.com/developit/web-worker> |
| d3 | [ISC](#isc) | Copyright 2010-2023 Mike Bostock |
| d3-sankey | [BSD-3-Clause](#bsd-3-clause) | Copyright 2015, Mike Bostock |
| cytoscape, cytoscape-cose-bilkent | [MIT](#mit) | Copyright (c) 2016-2023, The Cytoscape Consortium |
| cose-base, layout-base | [MIT](#mit) | Copyright (c) 2019 - present, iVis@Bilkent |
| dagre-d3-es, from dagre | [MIT](#mit) | Copyright (c) 2012-2014 Chris Pettitt |
| dayjs | [MIT](#mit) | Copyright (c) 2018-present, iamkun |
| js-yaml | [MIT](#mit) | Copyright (C) 2011-2015 by Vitaly Puzrin |
| KaTeX | [MIT](#mit) | Copyright (c) 2013-2020 Khan Academy and other contributors |
| khroma | [MIT](#mit) | Copyright (c) 2019-present Fabio Spampinato, Andrew Maney |
| lodash-es | [MIT](#mit) | Copyright OpenJS Foundation and other contributors; based on Underscore.js, copyright Jeremy Ashkenas, DocumentCloud and Investigative Reporters & Editors |
| mdast-util-from-markdown, micromark | [MIT](#mit) | Copyright (c) Titus Wormer |
| non-layered-tidy-tree-layout | [MIT](#mit) | Copyright (c) 2019 Michael Wong |
| sanitize-url | [MIT](#mit) | Copyright (c) 2017 Braintree |
| stylis | [MIT](#mit) | Copyright (c) 2016-present Sultan Tarimo |
| ts-dedent | [MIT](#mit) | Copyright (c) 2018 Tamino Martinius |
| uuid | [MIT](#mit) | Copyright (c) 2010-2020 Robert Kieffer and other contributors |

The binary also holds the Go modules that `go version -m` prints for it, unchanged. Their sources
and licenses are at the paths it names; the Docker image has the texts in
`/usr/share/licenses/stend/modules`, the archives of a release in `licenses`. One,
`layeh.com/gopher-luar`, is under the MPL-2.0.

## MIT

```text
Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## ISC

```text
Permission to use, copy, modify, and/or distribute this software for any
purpose with or without fee is hereby granted, provided that the above
copyright notice and this permission notice appear in all copies.

THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL WARRANTIES
WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR
ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN
ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF
OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.
```

## BSD-3-Clause

```text
Redistribution and use in source and binary forms, with or without modification,
are permitted provided that the following conditions are met:

* Redistributions of source code must retain the above copyright notice, this
  list of conditions and the following disclaimer.

* Redistributions in binary form must reproduce the above copyright notice,
  this list of conditions and the following disclaimer in the documentation
  and/or other materials provided with the distribution.

* Neither the name of the author nor the names of contributors may be used to
  endorse or promote products derived from this software without specific prior
  written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS "AS IS" AND
ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT LIMITED TO, THE IMPLIED
WARRANTIES OF MERCHANTABILITY AND FITNESS FOR A PARTICULAR PURPOSE ARE
DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT OWNER OR CONTRIBUTORS BE LIABLE FOR
ANY DIRECT, INDIRECT, INCIDENTAL, SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES
(INCLUDING, BUT NOT LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES;
LOSS OF USE, DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON
ANY THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE OF THIS
SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```
