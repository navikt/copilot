import { createServer } from "node:http";

createServer((_request, response) => {
  response.writeHead(200, { "Content-Type": "application/json" });
  response.end(
    JSON.stringify({
      servers: [
        {
          server: { name: "io.github.navikt/test-server", title: "Testserver", description: "MCP-server for test" },
          _meta: { "io.modelcontextprotocol.registry/official": { status: "active" } },
        },
      ],
    })
  );
}).listen(3996, "127.0.0.1");
