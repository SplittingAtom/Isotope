import { Menu } from "@base-ui/react/menu";
import { Check, LogOut, User } from "lucide-react";
import { useTheme } from "next-themes";
import { toast } from "sonner";
import { type Me, signOut } from "../api/client";
import { buttonStyle } from "../ui/button";

const themes = { system: "As this computer", light: "Light", dark: "Dark", "tokyo-night": "Tokyo Night" };
const item = "flex cursor-default items-center gap-2 rounded-md px-2.5 py-1.5 text-sm outline-none data-highlighted:bg-accent data-highlighted:text-accent-foreground";

export function UserMenu({ me }: { me: Me }) {
  const { theme, setTheme } = useTheme();
  return (
    <Menu.Root>
      <Menu.Trigger className={buttonStyle({ intent: "quiet" })} aria-label={`Account: ${me.name || me.email}`}>
        <User aria-hidden />
        <span className="max-w-40 truncate max-sm:hidden">{me.name || me.email}</span>
      </Menu.Trigger>
      <Menu.Portal>
        <Menu.Positioner sideOffset={6} align="end" className="z-50">
          <Menu.Popup className="popup w-60 rounded-lg border bg-popover p-1 shadow-lg outline-none">
            <div className="px-2.5 py-2 text-sm">
              <div className="truncate font-medium">{me.name || me.email}</div>
              <div className="truncate text-muted-foreground">{me.email}</div>
              {me.administrator && <div className="mt-1 text-muted-foreground">Platform administrator</div>}
            </div>
            <Menu.Separator className="my-1 h-px bg-border" />
            <Menu.Group>
              <Menu.GroupLabel className="px-2.5 py-1 text-xs text-muted-foreground">Theme</Menu.GroupLabel>
              <Menu.RadioGroup value={theme} onValueChange={setTheme}>
                {Object.entries(themes).map(([value, label]) => (
                  <Menu.RadioItem key={value} value={value} className={item}>
                    <span className="size-4">
                      <Menu.RadioItemIndicator>
                        <Check aria-hidden className="size-4" />
                      </Menu.RadioItemIndicator>
                    </span>
                    {label}
                  </Menu.RadioItem>
                ))}
              </Menu.RadioGroup>
            </Menu.Group>
            <Menu.Separator className="my-1 h-px bg-border" />
            <Menu.Item className={item} onClick={() => signOut().catch(() => toast.error("Signing out did not work. Try again shortly."))}>
              <LogOut aria-hidden className="size-4" />
              Sign out
            </Menu.Item>
          </Menu.Popup>
        </Menu.Positioner>
      </Menu.Portal>
    </Menu.Root>
  );
}
