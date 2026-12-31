/** Where the MCP server is: beside the console, at the same address. */
export const mcpAddress = (origin = location.origin) => `${origin}/mcp`;

export interface AgentClient {
  name: string;
  /** Where the settings go. */
  file: string;
  settings: (address: string, token: string) => string;
}

const headers = (token: string) => ({ Authorization: `Bearer ${token}` });
const json = (value: unknown) => JSON.stringify(value, null, 2);

/** Settings to paste, for the clients that many people have. */
export const clients: AgentClient[] = [
  { name: "Claude Code", file: ".mcp.json in the folder of your project", settings: (url, token) => json({ mcpServers: { isotope: { type: "http", url, headers: headers(token) } } }) },
  { name: "Cursor", file: ".cursor/mcp.json in the folder of your project", settings: (url, token) => json({ mcpServers: { isotope: { url, headers: headers(token) } } }) },
  { name: "VS Code", file: ".vscode/mcp.json in the folder of your project", settings: (url, token) => json({ servers: { isotope: { type: "http", url, headers: headers(token) } } }) },
];
