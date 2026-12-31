import { expect, test } from "vitest";
import { clients, mcpAddress } from "./agents";

test("the settings of every client are JSON with the address and the token", () => {
  const address = mcpAddress("https://isotope.example.com");
  expect(address).toBe("https://isotope.example.com/mcp");
  for (const { name, settings } of clients) {
    const [servers] = Object.values(JSON.parse(settings(address, "tok")) as Record<string, { isotope: unknown }>);
    expect(servers?.isotope, name).toMatchObject({ url: address, headers: { Authorization: "Bearer tok" } });
  }
});
