import "./app.css";
import { show } from "./app";

const root = document.querySelector("#app");
if (!root) {
  throw new Error("index.html has no element with the id app");
}
show(root);
