import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createBrowserRouter } from "react-router";
import { newQueryClient } from "./api/queries";
import { App, routes } from "./app";
import "./index.css";

const root = document.getElementById("root");
if (!root) throw new Error("index.html has no #root element");
createRoot(root).render(
  <StrictMode>
    <App queryClient={newQueryClient()} router={createBrowserRouter(routes)} />
  </StrictMode>,
);
