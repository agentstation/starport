import { createFileRoute } from "@tanstack/react-router";

import { DocumentsPanel } from "@/components/documents/DocumentsPanel";
import { PageHeader } from "@/components/shell/PageHeader";
import { queries, settle } from "@/lib/queries";

// A document read happens inside a chat request, before the model the caller
// asked for runs. The usage page reports one cost for the whole turn, so this
// is the page that separates what reading the document cost from what
// answering about it cost.

export const Route = createFileRoute("/documents")({
  component: DocumentsPage,
  // The page waits for the activity read. The catalog read, which prices
  // the recognition models, starts here too and is not awaited, so a gateway
  // that does not answer costs one read bound for each and not two.
  loader: ({ context }) => {
    void context.queryClient.prefetchQuery(queries.models());
    return settle(context.queryClient.ensureQueryData(queries.documentActivity()));
  },
});

function DocumentsPage() {
  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title="Documents"
        description="A chat request that names the file-parser plugin has its attachments read before the model sees them. This page shows which engine read them, how many pages it read, and what the pages cost."
      />
      <DocumentsPanel />
    </div>
  );
}
