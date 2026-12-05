/** The two signal layers TELEMETRY_SIGNALS' own `layer` field carries (see consent.ts/install.ts), in the
 *  order the guided wizard's Collect step shows them. */
export type Layer = 'infrastructure' | 'application'

export const LAYER_CARDS: Layer[] = ['infrastructure', 'application']
