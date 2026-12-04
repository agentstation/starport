import { QueryError } from "@/components/ui/QueryError";

// LoadFailed is the earlier name of the inline QueryError. It stays while
// the pages that use it move to QueryError (docs/TASKS.md, console primitive
// migration); delete it when no page imports it.
export function LoadFailed({
  what,
  error,
  onRetry,
}: {
  what: string;
  error?: unknown;
  onRetry?: () => void;
}) {
  return <QueryError variant="inline" what={what} error={error} onRetry={onRetry} />;
}
