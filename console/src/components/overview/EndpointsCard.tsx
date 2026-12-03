import { Card, CardTitle } from "@/components/ui/Card";
import { CopyButton } from "@/components/ui/CopyButton";

// EndpointsCard lists the three gateway URLs a client needs. The label of
// each row is its copy control: one element names the endpoint and copies
// it, so the row never says the same name twice. On a narrow card the origin
// truncates and the path stays whole: the path is the part that tells the
// rows apart, so it is the part a reader must always see.
export function EndpointsCard() {
  const origin = location.origin;
  const endpoints = [
    { label: "OpenAI SDK", path: "/v1" },
    { label: "OpenRouter SDK", path: "/api/v1" },
    { label: "Health", path: "/health/ready" },
  ];
  return (
    <Card>
      <CardTitle>Endpoints</CardTitle>
      <div className="flex flex-col gap-2">
        {endpoints.map((endpoint) => {
          const url = `${origin}${endpoint.path}`;
          return (
            <div key={endpoint.path} className="flex items-center gap-3">
              <CopyButton
                text={url}
                label={endpoint.label}
                className="-ml-1.5 w-32 justify-start"
              />
              <code
                title={url}
                className="flex min-w-0 flex-1 font-mono text-sm text-text-2"
              >
                <span className="min-w-0 truncate">{origin}</span>
                <span className="shrink-0">{endpoint.path}</span>
              </code>
            </div>
          );
        })}
      </div>
    </Card>
  );
}
