import { createFileRoute } from "@tanstack/react-router";

import { FilesPanel } from "@/components/files/FilesPanel";
import { PageHeader } from "@/components/shell/PageHeader";
import { hasSession } from "@/lib/api";
import { queries, settle } from "@/lib/queries";

// Files are the documents this gateway holds for an account. A chat request
// names one by its identifier instead of carrying its bytes, so the same
// document reaches a model many times without crossing the wire again.
//
// The page shows the account the credential belongs to. There is no
// deployment-wide file list, because the routes scope every answer to the
// caller and a console that read across accounts would need a route that does
// not exist.

export const Route = createFileRoute("/files")({
  component: FilesPage,
  // The page waits for the file list. The accounts read, which a console
  // session makes to name the account, starts here too and is not awaited,
  // so a gateway that does not answer costs one read bound for each and not
  // two.
  loader: ({ context }) => {
    if (hasSession()) void context.queryClient.prefetchQuery(queries.accounts());
    return settle(context.queryClient.ensureQueryData(queries.files()));
  },
});

function FilesPage() {
  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Files"
        description="The documents this account stores. A chat request names one by its identifier, and the gateway sends the bytes it already holds."
      />
      <FilesPanel />
    </div>
  );
}
