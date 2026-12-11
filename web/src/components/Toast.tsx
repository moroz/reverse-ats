import { useCallback } from "react";
import { toast as sonnerToast } from "sonner";

export type ToastTone = "ok" | "error";

export function useToast() {
  return useCallback((text: string, tone: ToastTone = "ok") => {
    if (tone === "error") {
      sonnerToast.error(text, { duration: 6000 });
    } else {
      sonnerToast.success(text, { duration: 3000 });
    }
  }, []);
}
