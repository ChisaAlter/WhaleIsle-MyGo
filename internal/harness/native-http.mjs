export function ownerRejection(connection, request, peer) {
  if (peer !== undefined) {
    return peer?.principal?.kind === 'owner' && !peer.signal?.aborted ? undefined : 403;
  }
  return typeof connection.requestRejection === 'function' ? connection.requestRejection(request) : 401;
}
