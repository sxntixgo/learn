---
title: Prose Kitchen Sink
---

# Heading One

## Heading Two

### Heading Three

#### Heading Four

##### Heading Five

###### Heading Six

**strong**, *em*, ***both***, ~~struck~~, `inline_code()`, and a [link](https://example.com "Title"), plus a <https://autolink.example> autolink.

![Alt text](https://example.com/img.png "Image title")

Entities: &amp; &lt; &copy; &#8212;. Ampersand in URL: [q](https://example.com/?a=1&b=2).

Hard break with two spaces:  
line two. Hard break with backslash: \
line three.

***

A tight list:

- one
- two

A loose list:

- alpha

- beta

A nested list:

- top
  - inner
    - deeper

An ordered list starting at 5:

5. five
6. six

> A blockquote
>
> > Nested quote
> >
> > - with a list

Indented code:

    indented();
    stays();

Raw HTML is stripped by the pipeline:

<div onclick="alert(1)">div text</div>

<script>alert(2)</script>

<!-- html comment -->

Final paragraph.
