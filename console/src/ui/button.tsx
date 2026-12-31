import { Button as Base } from "@base-ui/react/button";
import { cva, type VariantProps } from "class-variance-authority";
import type { ComponentProps } from "react";
import { cn } from "../lib/cn";

export const buttonStyle = cva(
  "inline-flex cursor-pointer items-center justify-center gap-2 rounded-md text-sm font-medium whitespace-nowrap transition-colors duration-150 disabled:cursor-not-allowed disabled:opacity-50 [&_svg]:size-4 [&_svg]:shrink-0",
  {
    variants: {
      intent: {
        primary: "bg-primary text-primary-foreground hover:bg-primary/90",
        secondary: "border border-border bg-card hover:bg-accent hover:text-accent-foreground",
        quiet: "text-muted-foreground hover:bg-secondary hover:text-foreground",
        destructive: "bg-destructive text-destructive-foreground hover:bg-destructive/90",
      },
      size: { md: "h-9 px-3.5", icon: "size-9" },
    },
    defaultVariants: { intent: "secondary", size: "md" },
  },
);

type Props = Omit<ComponentProps<typeof Base>, "className"> & VariantProps<typeof buttonStyle> & { className?: string };

export function Button({ intent, size, className, ...rest }: Props) {
  return <Base className={cn(buttonStyle({ intent, size }), className)} {...rest} />;
}
