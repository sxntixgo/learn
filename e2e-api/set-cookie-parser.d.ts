// set-cookie-parser 2.7 ships no types and @types/set-cookie-parser is not
// installed in this repo. Only the string-input overload of parse() (always an
// array) and the attributes the suite asserts on are declared — nothing else.
declare module 'set-cookie-parser' {
  export interface ParsedCookie {
    name: string;
    value?: string;
    expires?: string;
    maxAge?: number;
    domain?: string;
    path?: string;
    secure?: boolean;
    httpOnly?: boolean;
    sameSite?: 'Strict' | 'Lax' | 'None';
    extensions?: string[];
  }
  export function parse(setCookieString: string): ParsedCookie[];
}
