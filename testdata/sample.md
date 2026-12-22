---
title: Demo
---

# Heading One
## Heading Two
### Heading Three
#### Four

Setext Heading
==============

A paragraph with **bold**, *italic*, ***both***, ~~strike~~, `inline code`, a [link](https://example.com), an autolink https://golang.org, and a footnote[^1]. Smart "quotes" -- and ellipsis... Escaped \*stars\* &amp; entity.  
Hard break above. This is a very long line intended to demonstrate that wrapping works properly across the terminal width, including **bold text that spans a wrap boundary and keeps its style** correctly.

> A quote with *emphasis*
> > nested quote
>
> - list in quote

- Item one
  - Nested **bold**
    - Deep
- [x] Done task
- [ ] Open task

3. Three
4. Four
   1. Sub one
   2. Sub two

Loose list:

- a

- b

| Name | Qty | Price | Description |
|:-----|:---:|------:|-------------|
| Apple | 3 | $1.50 | A **tasty** fruit with `code` and a [link](https://x.y) |
| Banana | 12 | $0.25 | Long description text that should wrap inside the cell when the table is too wide for the terminal |
| 日本語 | 7 | $10 | wide chars |

Term
: Definition one
: Definition two

```go
package main

func main() { println("hi\tthere") }
```

    indented code

---

Image:

![alt text](zerg-debian.jpg)

<div>raw html</div>

[^1]: The footnote text.