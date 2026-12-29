// The room preset's tool-restriction piece (stand-in for the plugin's
// dshbot/ask-participant piece): the room parent only schedules and
// receives deliveries; member turns run in separate persistent sessions
// with their own capability guard.
export const inject = ['tools'];
export function apply(ctx) {
  ctx.tools.restrict({ allow: ['ask_participant', 'send_room_message'] });
}
