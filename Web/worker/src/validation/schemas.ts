import * as z from "zod/mini";
import { zValidator } from "@hono/zod-validator";

const HEX_64_REGEX = /^[0-9a-fA-F]{64}$/;
const WIREGUARD_KEY_REGEX = /^[A-Za-z0-9+/]{43}=$/;
const hexTokenSchema = z.string().check(z.regex(HEX_64_REGEX, "Invalid token"));
const wireGuardKeySchema = z.string().check(z.regex(WIREGUARD_KEY_REGEX));
const keyRequestBodySchema = z.strictObject({
  token: hexTokenSchema,
});

export const nordVpnCredentialsSchema = z.object({
  nordlynx_private_key: wireGuardKeySchema,
});

export function keyValidator() {
  return zValidator("json", keyRequestBodySchema, (result, context) => {
    if (result.success) {
      return;
    }

    const message = result.error.issues
      .map((issue) => issue.message)
      .join(", ");

    return context.json({ error: message }, 400);
  });
}
