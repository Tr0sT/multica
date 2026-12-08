import { renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { useDragClickGuard } from "./use-drag-click-guard";

it("cleans up the click guard and its timer when unmounted after repeated releases", () => {
  vi.useFakeTimers();
  try {
    const { result, unmount } = renderHook(() => useDragClickGuard());
    result.current.arm();
    result.current.release();
    result.current.release();

    expect(window.dispatchEvent(new MouseEvent("click", { cancelable: true }))).toBe(false);
    unmount();
    expect(vi.getTimerCount()).toBe(0);
    expect(window.dispatchEvent(new MouseEvent("click", { cancelable: true }))).toBe(true);
  } finally {
    vi.useRealTimers();
  }
});
