import { useQuery } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";

import { queries } from "@/lib/queries";

// A model record names its authors by id and name alone. Whether the logo
// route serves an author's mark is in the authors list (`has_logo`), so a
// surface that draws a model's author logo reads it here and passes it to
// EntityLogo. The rule:
//   list pending          deferred: hold the frame, ask nothing yet
//   author in the list    hasMark is the list's has_logo
//   not in the list       hasMark is unknown, and the route is asked,
//                         because the route serves a bundled mark by id
//                         before it reads the catalog
//   list read failed      hasMark is unknown, and the route is asked
export type AuthorMark = { hasMark?: boolean; deferred: boolean };

export function useAuthorMarks(): (authorId: string) => AuthorMark {
  const authors = useQuery(queries.authors());
  const byId = useMemo(
    () => new Map((authors.data ?? []).map((author) => [author.id, author.has_logo])),
    [authors.data],
  );
  const pending = authors.isPending;
  return useCallback(
    (authorId: string) => (pending ? { deferred: true } : { hasMark: byId.get(authorId), deferred: false }),
    [pending, byId],
  );
}
