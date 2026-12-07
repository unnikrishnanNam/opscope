import { ChangesIcon } from "../../components/icons.jsx";
import { changesLink } from "../../pages/changesRequest.js";

// The Changes page, narrowed to the picked namespace: "Changes in shop".
// ("Changes" itself is a page, from sections.js.)
export const changes = {
  id: "changes",
  commands: (ctx) => {
    if (!ctx.cluster || !ctx.namespace) return [];
    return [
      {
        id: "changes.namespace",
        title: `Changes in ${ctx.namespace}`,
        group: "Changes",
        icon: ChangesIcon,
        keywords: ["history", "what changed", "who changed"],
        to: changesLink(ctx.cluster.id, {}, ctx.nsSearch),
      },
    ];
  },
};
