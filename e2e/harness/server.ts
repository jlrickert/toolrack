import { spawn, type ChildProcess } from 'node:child_process';
import path from 'node:path';
import readline from 'node:readline';

export const repoRoot = path.resolve(import.meta.dirname, '..', '..');
export const serverBinary = path.join(import.meta.dirname, '..', '.bin', 'e2eserver');

/** The fixtures the server seeds: made-up people and what they have. */
export type Fixture = 'solo' | 'team' | 'public' | 'full';

/** Who signs in with a password. */
export interface Person {
  username: string;
  password: string;
}

/** Who the made-up sign-in provider says is at its keyboard. */
export interface ProviderPerson {
  Subject: string;
  Username?: string;
  Name?: string;
  Email?: string;
  Roles?: string[];
}

interface Ready {
  url: string;
  admin: Person;
  people: string[];
  password: string;
  token: string;
  issuer?: string;
}

/** A running toolrack with its own database, as scripts/e2eserver serves it. */
export class Server {
  readonly url: string;
  readonly admin: Person;
  /** The fixture's made-up people, by username. */
  readonly people: string[];
  /** An access token of the administrator's that may manage. */
  readonly token: string;
  /** The made-up sign-in provider's address, when the server has one. */
  readonly issuer?: string;
  private readonly password: string;
  private readonly child: ChildProcess;
  private readonly lines: readline.Interface;
  private readonly log: string[];

  private constructor(child: ChildProcess, lines: readline.Interface, log: string[], ready: Ready) {
    this.child = child;
    this.lines = lines;
    this.log = log;
    this.url = ready.url;
    this.admin = ready.admin;
    this.people = ready.people;
    this.password = ready.password;
    this.token = ready.token;
    this.issuer = ready.issuer;
  }

  /** Starts a server seeded with a fixture, and waits until it is ready. */
  static async start(fixture: Fixture, oidc: boolean): Promise<Server> {
    const args = ['-fixture', fixture];
    if (oidc) args.push('-oidc');
    // Nothing of the caller's environment but what the program needs, so no
    // TOOLRACK_* setting of a developer's reaches it.
    const env: NodeJS.ProcessEnv = {
      PATH: process.env.PATH,
      HOME: process.env.HOME,
      TMPDIR: process.env.TMPDIR,
      TEST_DATABASE_URL: process.env.TEST_DATABASE_URL,
    };
    const child = spawn(serverBinary, args, { env, stdio: ['pipe', 'pipe', 'pipe'] });
    const log: string[] = [];
    child.stderr!.setEncoding('utf8').on('data', (chunk: string) => log.push(chunk));
    const lines = readline.createInterface({ input: child.stdout! });
    const exited = new Promise<never>((_, reject) =>
      child.once('exit', (code) => reject(new Error(`e2eserver exited with ${code}:\n${log.join('')}`))),
    );
    // Exiting later, when stopped, is not a failure.
    exited.catch(() => {});
    const first = new Promise<string>((resolve) => lines.once('line', resolve));
    const line = await Promise.race([first, exited]);
    return new Server(child, lines, log, JSON.parse(line) as Ready);
  }

  /** A made-up person of the fixture, with the password they all share. */
  person(username: string): Person {
    if (username === this.admin.username) return this.admin;
    if (!this.people.includes(username)) {
      throw new Error(`the fixture has no person "${username}"; it has ${this.people.join(', ') || 'nobody'}`);
    }
    return { username, password: this.password };
  }

  /** Says who is at the made-up provider's keyboard for the sign-ins that follow. */
  async signInAs(person: ProviderPerson): Promise<void> {
    if (!this.issuer) throw new Error('this server has no sign-in provider: use { oidc: true }');
    const done = new Promise<void>((resolve) => {
      const seen = (line: string) => {
        if (line.includes('"signInAs"')) {
          this.lines.off('line', seen);
          resolve();
        }
      };
      this.lines.on('line', seen);
    });
    this.child.stdin!.write(JSON.stringify({ signInAs: person }) + '\n');
    await done;
  }

  /** What the server has logged so far. */
  logs(): string {
    return this.log.join('');
  }

  /** Stops the server; it drops its database. */
  async stop(): Promise<void> {
    if (this.child.exitCode !== null) return;
    const exited = new Promise<void>((resolve) => this.child.once('exit', () => resolve()));
    this.child.stdin!.end();
    const timer = setTimeout(() => this.child.kill('SIGTERM'), 10_000);
    await exited;
    clearTimeout(timer);
  }
}
