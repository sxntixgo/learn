/*
 * Filtering the list of courses by tag. The filters are the tags the courses
 * really have, not a fixed list that could drift from them.
 */

/** The minimal shape either function needs — anything with a `tags` array. */
export interface Taggable {
  tags: readonly string[];
}

/**
 * The distinct tags across a course list, sorted for a stable render order
 * (locale-aware so the chip row doesn't reorder itself between runs).
 */
export function catalogTags(courses: readonly Taggable[]): string[] {
  const tags = new Set<string>();
  for (const course of courses) {
    for (const tag of course.tags) tags.add(tag);
  }
  return [...tags].sort((a, b) => a.localeCompare(b));
}

/**
 * Courses whose `tags` include `tag`, or every course when `tag` is `null`
 * (the "All courses" chip). A `tag` naming nothing any course carries — a
 * hand-typed URL, or a tag whose last course was just retagged — narrows to
 * an empty list rather than throwing; the page renders that as a distinct
 * empty state from "no courses at all".
 */
export function filterCoursesByTag<T extends Taggable>(courses: readonly T[], tag: string | null): T[] {
  if (tag === null) return [...courses];
  return courses.filter((course) => course.tags.includes(tag));
}
