export class CompositionGate {
  private composing = false;
  private pendingInput = false;

  start(): void {
    this.composing = true;
    this.pendingInput = false;
  }

  input(): boolean {
    if (!this.composing) {
      return true;
    }
    this.pendingInput = true;
    return false;
  }

  end(): boolean {
    this.composing = false;
    const pending = this.pendingInput;
    this.pendingInput = false;
    return pending;
  }
}
