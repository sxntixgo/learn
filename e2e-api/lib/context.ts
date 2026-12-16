// Types for the values global-setup.ts hands back from provide(). Vitest
// declares ProvidedContext as an empty interface, so without this augmentation
// inject('CONTRACT_API_URL') is a type error: its key parameter is constrained
// to `keyof ProvidedContext & string`, i.e. never. Every test file imports
// this module for that reason alone; it has no runtime behaviour beyond
// loading vitest's types.
import 'vitest';

declare module 'vitest' {
  interface ProvidedContext {
    CONTRACT_API_URL: string;
    CONTRACT_DB_URL: string;
    CONTRACT_SETUP_TOKEN: string;
  }
}
