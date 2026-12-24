// The page the browser tests load: the console over a real server, through a same-origin proxy that holds the service credential — as a
// host's own backend would, behind its own sign-in (rest-api.md: /v1 is for a host's backend, never for a browser). The proxy is mounted
// at the origin. A host that knows who is signed in passes `operator`; this page has no sign-in, so the console asks for a name.
import { createRoot } from "react-dom/client";
import { AdminConsole } from "../src/index.js";

const root = document.getElementById("root");
if (root === null) throw new Error("the host page has no #root");

createRoot(root).render(<AdminConsole baseUrl="" />);
