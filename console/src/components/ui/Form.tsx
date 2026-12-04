import { Link, type LinkProps } from "@tanstack/react-router";
import { cloneElement, isValidElement, useId, type ReactElement, type ReactNode } from "react";

// Shared form scaffolding (DESIGN.md): 36px controls on the raised
// ground with a hairline border that turns accent under focus-visible,
// beside the two-layer accent ring that tokens.css gives every
// focus-visible control. Routes compose these instead of restating the
// control contract.

export const INPUT_CLASS =
  "h-9 max-md:min-h-11 rounded-sm border border-border-2 bg-bg-raised px-3 text-sm text-text-1 outline-none transition-colors duration-150 ease-standard placeholder:text-text-3 focus-visible:border-accent aria-invalid:border-error";

export const TEXTAREA_CLASS =
  "rounded-sm border border-border-2 bg-bg-raised px-3 py-2 text-sm text-text-1 outline-none transition-colors duration-150 ease-standard placeholder:text-text-3 focus-visible:border-accent aria-invalid:border-error";

// The control props Field wires. A control that spreads its props gets the
// description and error linked and the invalid state marked; a control
// that does not still renders, and the text beside it still reads.
type ControlProps = {
  id?: string;
  "aria-describedby"?: string;
  "aria-invalid"?: boolean | "true" | "false";
  "aria-required"?: boolean | "true" | "false";
};

// Field owns one labelled control and the text around it: the label, an
// optional required mark, the error when there is one, and the hint. It
// links the error and the hint to the control through aria-describedby
// and marks the control invalid, so the message a sighted person reads
// beside the box is the message a screen reader hears at the box. The
// error and the hint sit outside the label element, so the control's name
// stays the label and the rest arrives as its description.
export function Field({
  label,
  hint,
  error,
  required = false,
  children,
}: {
  label: string;
  hint?: string;
  error?: string;
  required?: boolean;
  children: ReactNode;
}) {
  const id = useId();
  const hintId = hint ? `${id}-hint` : undefined;
  const errorId = error ? `${id}-error` : undefined;
  const controlId = labelsById(children) ? (children.props.id ?? `${id}-control`) : undefined;
  const control = isValidElement<ControlProps>(children)
    ? cloneElement(children, {
        ...(controlId && { id: controlId }),
        "aria-describedby":
          [children.props["aria-describedby"], errorId, hintId].filter(Boolean).join(" ") ||
          undefined,
        "aria-invalid": error ? true : children.props["aria-invalid"],
        "aria-required": required ? true : children.props["aria-required"],
      })
    : children;
  const text = (
    <>
      {label}
      {required && (
        <span aria-hidden="true" className="ml-0.5 text-error">
          *
        </span>
      )}
    </>
  );
  return (
    <div className="flex flex-col gap-1.5">
      {controlId ? (
        <>
          <label htmlFor={controlId} className="text-xs font-medium text-text-2">
            {text}
          </label>
          {control}
        </>
      ) : (
        <label className="flex flex-col gap-1.5">
          <span className="text-xs font-medium text-text-2">{text}</span>
          {control}
        </label>
      )}
      {error && (
        <span id={errorId} role="alert" className="text-xs text-error">
          {error}
        </span>
      )}
      {hint && (
        <span id={hintId} className="text-xs text-text-3">
          {hint}
        </span>
      )}
    </div>
  );
}

// labelsById says if Field points its label at the child by ID and puts
// the child beside the label rather than inside it. A label without a for
// attribute labels its first labelable descendant, and a composite control
// can hold a button before its text box: a chip input puts each chip's
// remove button first. That button then took the field's name, and a click
// on the label text pressed it. A label around the control also adds the
// control's text, such as each chip, to the name. A component or a native
// control takes the ID, and every control component here passes it to its
// focus target. A plain layout element around a group cannot be labelled,
// so the label keeps wrapping the group and labels its first control.
function labelsById(children: ReactNode): children is ReactElement<ControlProps> {
  if (!isValidElement<ControlProps>(children)) return false;
  return typeof children.type !== "string" || LABELABLE.has(children.type);
}

const LABELABLE = new Set(["input", "select", "textarea", "button"]);

// CheckboxField is a checkbox with its label. The whole label is the
// target: 24px tall at least, 44px below md (DESIGN.md), so a 16px box is
// not the only place a pointer can land.
export function CheckboxField({
  checked,
  onChange,
  disabled,
  children,
}: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  disabled?: boolean;
  children: ReactNode;
}) {
  return (
    <label className="flex min-h-6 cursor-pointer items-center gap-2 text-sm text-text-2 has-disabled:cursor-default has-disabled:opacity-50 max-md:min-h-11">
      <input
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(event) => onChange(event.target.checked)}
        className="size-4 shrink-0 accent-(--accent)"
      />
      <span>{children}</span>
    </label>
  );
}

export function GhostButton({
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type="button"
      {...props}
      className="flex h-9 max-md:min-h-11 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-sm px-3 text-sm text-text-2 transition-colors duration-150 ease-standard hover:bg-bg-hover disabled:opacity-50"
    >
      {children}
    </button>
  );
}

const PRIMARY_CLASS =
  "flex h-9 max-md:min-h-11 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-sm bg-accent px-4 text-sm font-medium text-accent-ink transition-colors duration-150 ease-standard hover:bg-accent-hover disabled:opacity-50";

export function PrimaryButton({
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button type="button" {...props} className={PRIMARY_CLASS}>
      {children}
    </button>
  );
}

// PrimaryLink is the primary action when the action goes to another page,
// for example the one step an empty state names. It looks like PrimaryButton
// and is a link, so it opens in a new tab and reads as navigation.
export function PrimaryLink({
  to,
  children,
}: {
  to: LinkProps["to"];
  children: React.ReactNode;
}) {
  return (
    <Link to={to} className={PRIMARY_CLASS}>
      {children}
    </Link>
  );
}

// DestructiveButton is the error-solid confirm action of a destructive
// dialog (DESIGN.md buttons). The dialog restates the object name; this
// button names the verb.
export function DestructiveButton({
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type="button"
      {...props}
      className="flex h-9 max-md:min-h-11 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-sm bg-error px-4 text-sm font-medium text-error-ink transition-opacity duration-150 ease-standard hover:opacity-90 disabled:opacity-50"
    >
      {children}
    </button>
  );
}

export function RowAction({
  children,
  ...props
}: React.ButtonHTMLAttributes<HTMLButtonElement>) {
  return (
    <button
      type="button"
      {...props}
      className="flex h-7 max-md:h-11 max-md:min-w-11 items-center max-md:justify-center rounded-xs px-2 text-xs text-text-3 transition-colors duration-150 ease-standard hover:bg-bg-hover hover:text-text-2 disabled:opacity-50"
    >
      {children}
    </button>
  );
}
