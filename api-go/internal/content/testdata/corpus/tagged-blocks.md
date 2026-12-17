# Tagged Blocks

```rubric
criteria:
  - name: Spotted the shallow module
    max: 5
    track: cx
  - name: Review tone
    max: 3
```

```chart
kind: bar
caption: Lessons completed per module
data:
  - { label: MCP servers, value: 5 }
  - { label: Agents, value: 6 }
```

```chart
kind: line
caption: Enrollment over time
data: ./enrollment.csv
```

```figure
caption: A diagram of the pipeline
svg: |
  <svg viewBox="0 0 100 40"><rect width="100" height="40" fill="currentColor" /></svg>
```

```mermaid
%% caption: How a lesson is imported
graph LR; A-->B;
```

```mermaid
%% just a note
graph TD;
  A[Start] --> B{Choice};
  B -->|yes| C[Do it];
```
