# Code Annotations

```python
def review(diff):
    for hunk in diff.hunks:        # [!note cx] Shallow module: interface as complex as the body
        pass
```

```js
const a = 1; // [!note cr] a note
// [!note cx] whole-line marker
const b = 2; // [!note]
const c = 3; // not a marker, just a comment
```

```sql
select 1; -- [!note] sql note
```

Inline mention `# [!note cx] not a real marker` stays, and so does this: [!note cr] also not a marker.
