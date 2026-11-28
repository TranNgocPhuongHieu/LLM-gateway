import { describe, expect, it } from "vitest";

import type { Channel } from "../types";
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  transformChannelToFormDefaults,
  transformFormDataToUpdatePayload,
} from "./channel-form";

const baseChannel = {
  id: 25,
  name: "Claude-kiro",
  type: 14,
  status: 1,
  settings: '{"allow_speed":false,"rpm_limit":12}',
  channel_info: { multi_key_mode: "random" },
} as unknown as Channel;

describe("channel rpm_limit setting", () => {
  it("reads rpm_limit from channel settings", () => {
    expect(transformChannelToFormDefaults(baseChannel).rpm_limit).toBe(12);
  });

  it("writes a positive rpm_limit and removes it when cleared", () => {
    const values = { ...transformChannelToFormDefaults(baseChannel), rpm_limit: 30 };
    expect(JSON.parse(transformFormDataToUpdatePayload(values, 25).settings as string).rpm_limit).toBe(30);

    const cleared = { ...values, rpm_limit: 0 };
    expect(JSON.parse(transformFormDataToUpdatePayload(cleared, 25).settings as string)).not.toHaveProperty(
      "rpm_limit",
    );
  });

  it("defaults to no limit", () => {
    expect(CHANNEL_FORM_DEFAULT_VALUES.rpm_limit).toBe(0);
  });
});
