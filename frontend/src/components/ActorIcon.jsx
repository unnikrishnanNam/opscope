import { actorClassLabel } from "../pages/changesRequest.js";
import { AutomationIcon, ControllerIcon, PersonIcon, UnknownActorIcon } from "./icons.jsx";
import "./ActorIcon.css";

const ICONS = { person: PersonIcon, automation: AutomationIcon, controller: ControllerIcon, unknown: UnknownActorIcon };

// ActorIcon: who made a change, as an icon in its class's colour (the
// same colour as the Changes chart). It carries its words for screen
// readers, unless `decorative` (the text beside it already says them).
//
//   cls   person, automation, controller or unknown
export default function ActorIcon({ cls, size = 18, decorative = false }) {
  const known = ICONS[cls] ? cls : "unknown";
  const Icon = ICONS[known];
  return (
    <span className={`actor-icon actor-${known}`} title={decorative ? undefined : actorClassLabel(known)}>
      <Icon size={size} />
      {!decorative && <span className="visually-hidden">{actorClassLabel(known)}:</span>}
    </span>
  );
}
